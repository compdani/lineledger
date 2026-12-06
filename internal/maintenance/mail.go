package maintenance

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
)

func (s *Service) sendAlert(ctx context.Context, lease *jobs.Lease) error {
	var alert Alert
	if err := json.Unmarshal(lease.Work().Payload, &alert); err != nil {
		return jobs.ErrPermanent
	}
	return s.sendAlertMail(ctx, lease, alert)
}

// sendAlertMail rechecks the alert condition and recipient eligibility inside
// the same lease that delivers it. A job that already recovered, a window that
// aged out, or a site admin who lost the flag is marked delivered with a
// reason instead of emailing a stale page.
func (s *Service) sendAlertMail(ctx context.Context, lease *jobs.Lease, alert Alert) error {
	if alert.Check != "" {
		present, err := s.alertCondition(ctx, alert)
		if err != nil {
			return err
		}
		if !present {
			return lease.RecordDelivery("rechecked:clear")
		}
	}
	if alert.SiteAdminOnly {
		admin, err := s.app.FindFirstRecordByFilter(auth.CollectionUsers,
			"email = {:email} && site_admin = true && active = true && verified = true && disabled_at = ''",
			dbx.Params{"email": alert.Recipient})
		if err != nil || admin == nil {
			return lease.RecordDelivery("rechecked:ineligible")
		}
	}
	if !s.app.Settings().SMTP.Enabled {
		// Laravel's log mailer records instead of failing when no server is
		// configured. Keep only routing metadata out of the log.
		s.app.Logger().Info("mail logged (SMTP is not configured)",
			"recipient", alert.Recipient, "subject", alert.Subject)
		return lease.RecordDelivery("logged")
	}
	return s.sendMail(ctx, lease, alert)
}

func (s *Service) alertCondition(ctx context.Context, alert Alert) (bool, error) {
	start := alert.WindowStart
	end := alert.WindowEnd
	if end.IsZero() {
		end = time.Now().UTC()
	}
	if start.IsZero() || !end.After(start) {
		return true, nil
	}
	window := jobs.Window{Start: end}
	lookback := end.Sub(start)
	switch alert.Check {
	case "failed_jobs":
		total, err := s.failedJobsCountWithin(ctx, window, lookback)
		return total > 0, err
	case "security":
		result, err := s.securityFindingsWithin(ctx, window, lookback)
		if err != nil {
			return false, err
		}
		return result.total() > 0 || result.Revocations >= s.SecurityKeyRevocations, nil
	default:
		return true, nil
	}
}

// mailDelivery is one composed customer or operator message, including every
// recipient class and optional sender identity.
type mailDelivery struct {
	To, Cc, Bcc []string
	Subject     string
	Text, HTML  string
	ReplyTo     string
	SenderName  string
	Attachments []mailAttachment
}

func (s *Service) sendMail(ctx context.Context, lease *jobs.Lease, alert Alert) error {
	return s.deliverMail(ctx, lease, mailDelivery{To: []string{alert.Recipient}, Subject: alert.Subject, Text: alert.Text}, nil)
}

type mailAttachment struct {
	name, mimeType string
	data           []byte
}

func (s *Service) deliverMail(ctx context.Context, lease *jobs.Lease, delivery mailDelivery, authorize func(core.App) (bool, error)) error {
	message, addresses, from, err := s.composeMail(delivery)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	client, closeClient, err := connectSMTP(ctx, s.app.Settings().SMTP)
	if err != nil {
		return err
	}
	defer closeClient()
	if err := client.Mail(from); err != nil {
		return err
	}
	for _, recipient := range addresses {
		if err := client.Rcpt(recipient); err != nil {
			return err
		}
	}
	data, err := client.Data()
	if err != nil {
		return err
	}
	// Persist the attempt before writing the message. If acknowledgement
	// is lost after DATA, the receiver may already have accepted it.
	if err := lease.BeginDeliveryIf(authorize); err != nil {
		return err
	}
	if _, err := data.Write(message); err != nil {
		return err
	}
	if err := data.Close(); err != nil {
		return err
	}
	return lease.RecordDelivery("smtp-accepted")
}

// composeMail validates one delivery and renders its MIME message.
func (s *Service) composeMail(delivery mailDelivery) ([]byte, []string, string, error) {
	if delivery.Subject == "" || strings.ContainsAny(delivery.Subject, "\r\n") {
		return nil, nil, "", jobs.ErrPermanent
	}
	settings := s.app.Settings()
	if !settings.SMTP.Enabled {
		return nil, nil, "", errors.New("SMTP is disabled")
	}
	from, err := mail.ParseAddress(settings.Meta.SenderAddress)
	if err != nil {
		return nil, nil, "", jobs.ErrPermanent
	}
	if len(delivery.To) == 0 {
		return nil, nil, "", jobs.ErrPermanent
	}
	addresses, to := make([]string, 0, len(delivery.To)), make([]string, 0, len(delivery.To))
	for _, recipient := range delivery.To {
		address, err := mail.ParseAddress(recipient)
		if err != nil {
			return nil, nil, "", jobs.ErrPermanent
		}
		addresses, to = append(addresses, address.Address), append(to, address.String())
	}
	for _, recipient := range append(append([]string{}, delivery.Cc...), delivery.Bcc...) {
		address, err := mail.ParseAddress(recipient)
		if err != nil {
			return nil, nil, "", jobs.ErrPermanent
		}
		addresses = append(addresses, address.Address)
	}
	from.Name = settings.Meta.SenderName
	if delivery.SenderName != "" {
		from.Name = delivery.SenderName
		if at := strings.LastIndex(from.Address, "@"); at >= 0 {
			from.Address = "no-reply" + from.Address[at:]
		}
	}
	var message bytes.Buffer
	fmt.Fprintf(&message, "From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\n",
		from.String(), strings.Join(to, ", "), mime.QEncoding.Encode("utf-8", delivery.Subject))
	if len(delivery.Cc) > 0 {
		fmt.Fprintf(&message, "Cc: %s\r\n", strings.Join(delivery.Cc, ", "))
	}
	if delivery.ReplyTo != "" {
		address, err := mail.ParseAddress(delivery.ReplyTo)
		if err != nil {
			return nil, nil, "", jobs.ErrPermanent
		}
		fmt.Fprintf(&message, "Reply-To: %s\r\n", address.String())
	}
	if len(delivery.Attachments) == 0 {
		fmt.Fprintf(&message, "Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n%s\r\n", delivery.Text)
	} else if err := writeAttachments(&message, delivery.Text, delivery.Attachments); err != nil {
		return nil, nil, "", err
	}
	return message.Bytes(), addresses, from.Address, nil
}

func writeAttachments(message *bytes.Buffer, text string, attachments []mailAttachment) error {
	mixed := multipart.NewWriter(message)
	fmt.Fprintf(message, "Content-Type: %s\r\n\r\n", mime.FormatMediaType("multipart/mixed", map[string]string{"boundary": mixed.Boundary()}))
	part, err := mixed.CreatePart(textproto.MIMEHeader{
		"Content-Type": {"text/plain; charset=utf-8"}, "Content-Transfer-Encoding": {"quoted-printable"},
	})
	if err != nil {
		return err
	}
	body := quotedprintable.NewWriter(part)
	if _, err := body.Write([]byte(text)); err != nil {
		return err
	}
	if err := body.Close(); err != nil {
		return err
	}
	for _, attachment := range attachments {
		part, err := mixed.CreatePart(textproto.MIMEHeader{
			"Content-Type": {attachment.mimeType}, "Content-Transfer-Encoding": {"base64"},
			"Content-Disposition": {mime.FormatMediaType("attachment", map[string]string{"filename": attachment.name})},
		})
		if err != nil {
			return err
		}
		// 57 bytes produce one 76-character base64 line.
		for offset := 0; offset < len(attachment.data); offset += 57 {
			chunk := attachment.data[offset:min(offset+57, len(attachment.data))]
			if _, err := fmt.Fprint(part, base64.StdEncoding.EncodeToString(chunk), "\r\n"); err != nil {
				return err
			}
		}
	}
	return mixed.Close()
}

func connectSMTP(ctx context.Context, cfg core.SMTPConfig) (*smtp.Client, func(), error) {
	address := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	dialer := &net.Dialer{}
	var conn net.Conn
	var err error
	tlsConfig := &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}
	if cfg.TLS {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tlsConfig}).DialContext(ctx, "tcp", address)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	closeConn := func() {
		stop()
		_ = conn.Close()
	}
	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		closeConn()
		return nil, nil, err
	}
	if err := configureSMTP(client, cfg, tlsConfig); err != nil {
		closeConn()
		return nil, nil, err
	}
	return client, closeConn, nil
}

func configureSMTP(client *smtp.Client, cfg core.SMTPConfig, tlsConfig *tls.Config) error {
	if cfg.LocalName != "" {
		if err := client.Hello(cfg.LocalName); err != nil {
			return err
		}
	}
	if offered, _ := client.Extension("STARTTLS"); !cfg.TLS && offered {
		if err := client.StartTLS(tlsConfig); err != nil {
			return err
		}
	}
	if cfg.Username == "" && cfg.Password == "" {
		return nil
	}
	var auth smtp.Auth = smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
	if cfg.AuthMethod == "LOGIN" {
		auth = smtpLogin{cfg.Username, cfg.Password}
	}
	return client.Auth(auth)
}

type smtpLogin struct {
	username, password string
}

func (a smtpLogin) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS {
		return "", nil, errors.New("SMTP LOGIN requires TLS")
	}
	return "LOGIN", nil, nil
}

func (a smtpLogin) Next(challenge []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(string(challenge))) {
	case "username:":
		return []byte(a.username), nil
	case "password:":
		return []byte(a.password), nil
	default:
		return nil, errors.New("unexpected SMTP LOGIN challenge")
	}
}
