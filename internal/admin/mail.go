package admin

import (
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/mailer"
)

type mailSettingsResponse struct {
	Configured  bool   `json:"configured"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	HasPassword bool   `json:"has_password"`
	FromAddress string `json:"from_address"`
	FromName    string `json:"from_name"`
	TLS         bool   `json:"tls"`
	Status      string `json:"status"`
}

func (s *Service) mailSettings() mailSettingsResponse {
	settings := s.app.Settings()
	out := mailSettingsResponse{
		Host:        settings.SMTP.Host,
		Port:        settings.SMTP.Port,
		Username:    settings.SMTP.Username,
		HasPassword: settings.SMTP.Password != "",
		FromAddress: settings.Meta.SenderAddress,
		FromName:    settings.Meta.SenderName,
		TLS:         settings.SMTP.TLS,
	}
	out.Configured = out.Host != "" && settings.SMTP.Enabled && validAddress(out.FromAddress)
	switch {
	case out.Configured:
		out.Status = "saved"
	case out.Host != "":
		out.Status = "disabled"
	default:
		out.Status = "unconfigured"
	}
	return out
}

func (s *Service) mailConfigured() bool { return s.mailSettings().Configured }

func validAddress(value string) bool {
	value = strings.TrimSpace(value)
	parsed, err := mail.ParseAddress(value)
	return err == nil && parsed.Address == value && utf8.RuneCountInString(value) <= 255
}

func (s *Service) handleGetMail(e *core.RequestEvent) error {
	if _, err := s.authorize(e); err != nil {
		return err
	}
	return e.JSON(http.StatusOK, s.mailSettings())
}

func (s *Service) handleSaveMail(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	var body struct {
		Host        string `json:"host"`
		Port        any    `json:"port"`
		Username    string `json:"username"`
		Password    string `json:"password"`
		FromAddress string `json:"from_address"`
		FromName    string `json:"from_name"`
		TLS         *bool  `json:"tls"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	fields := map[string][]string{}
	host, ok := textField(body.Host, 255, true)
	if !ok || hasControl(host) {
		fields["host"] = []string{"The SMTP server is required."}
	}
	port := 0
	switch value := body.Port.(type) {
	case float64:
		if value >= 1 && value <= 65535 && value == float64(int(value)) {
			port = int(value)
		}
	case string:
		port, _ = strconv.Atoi(strings.TrimSpace(value))
	default:
		port = 0
	}
	if port < 1 || port > 65535 {
		fields["port"] = []string{"The port must be between 1 and 65535."}
	}
	fromAddress := strings.TrimSpace(body.FromAddress)
	if !validAddress(fromAddress) {
		fields["from_address"] = []string{"The send-from address must be a valid email address."}
	}
	username, ok := textField(body.Username, 255, false)
	if !ok || hasControl(username) {
		fields["username"] = []string{"The username may not contain control characters."}
	}
	if utf8.RuneCountInString(body.Password) > 255 || strings.ContainsAny(body.Password, "\r\n") {
		fields["password"] = []string{"Use at most 255 characters and no line breaks."}
	}
	fromName, ok := textField(body.FromName, 255, true)
	if !ok || hasControl(fromName) {
		fields["from_name"] = []string{"The send-from name is required."}
	}
	if len(fields) != 0 {
		return validationError(e, fields)
	}
	settings, err := s.app.Settings().Clone()
	if err != nil {
		return e.InternalServerError("Couldn't read the mail settings.", err)
	}
	settings.SMTP.Enabled = true
	settings.SMTP.Host = host
	settings.SMTP.Port = port
	settings.SMTP.Username = username
	if body.Password != "" {
		settings.SMTP.Password = body.Password
	}
	if body.TLS != nil {
		settings.SMTP.TLS = *body.TLS
	}
	settings.Meta.SenderAddress = fromAddress
	settings.Meta.SenderName = fromName
	if err := s.app.Save(settings); err != nil {
		return e.InternalServerError("Couldn't save the mail settings.", err)
	}
	if err := s.recordAdminEvent(e, "mail_settings_updated", "", "", call.user.Email(), map[string]any{
		"actor":        call.user.Email(),
		"host":         host,
		"port":         port,
		"from_address": fromAddress,
	}); err != nil {
		return e.InternalServerError("Mail settings were saved but the audit event could not be written.", err)
	}
	return e.JSON(http.StatusOK, s.mailSettings())
}

func (s *Service) handleTestMail(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	if !s.mailConfigured() {
		return e.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "Email isn't set up yet, so a test message cannot be delivered.",
			"code":    "mail_unconfigured",
		})
	}
	settings := s.app.Settings()
	if err := s.app.NewMailClient().Send(&mailer.Message{
		From:    mail.Address{Name: settings.Meta.SenderName, Address: settings.Meta.SenderAddress},
		To:      []mail.Address{{Address: call.user.Email()}},
		Subject: "Juniper Tally test email",
		Text:    "This is a test message from Juniper Tally. If you can read it, outgoing email works.",
	}); err != nil {
		s.app.Logger().Warn("admin test email failed", "error", err)
		return e.JSON(http.StatusBadGateway, map[string]any{
			"message": "The test email could not be sent.",
			"code":    "mail_send_failed",
		})
	}
	return e.JSON(http.StatusOK, map[string]any{"sent": true, "to": call.user.Email()})
}

func (s *Service) handleForgetMail(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	settings, err := s.app.Settings().Clone()
	if err != nil {
		return e.InternalServerError("Couldn't read the mail settings.", err)
	}
	settings.SMTP.Enabled = false
	settings.SMTP.Host = ""
	settings.SMTP.Port = 0
	settings.SMTP.Username = ""
	settings.SMTP.Password = ""
	if err := s.app.Save(settings); err != nil {
		return e.InternalServerError("Couldn't remove the mail settings.", err)
	}
	if err := s.recordAdminEvent(e, "mail_settings_updated", "", "", call.user.Email(), map[string]any{
		"actor":  call.user.Email(),
		"action": "forgotten",
	}); err != nil {
		return e.InternalServerError("Mail settings were removed but the audit event could not be written.", err)
	}
	return e.JSON(http.StatusOK, s.mailSettings())
}
