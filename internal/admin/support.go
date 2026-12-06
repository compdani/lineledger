package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/maintenance"
)

const supportPerPage = 25

var supportTypes = map[string]string{
	"general": "General",
	"bug":     "Bug or issue",
	"feature": "Feature request",
}

var supportStatuses = map[string]string{
	"open":     "Open",
	"answered": "Answered",
	"resolved": "Resolved",
}

type supportTicketRow struct {
	ID           string `json:"id"`
	Subject      string `json:"subject"`
	Type         string `json:"type"`
	TypeLabel    string `json:"type_label"`
	Status       string `json:"status"`
	StatusLabel  string `json:"status_label"`
	UserID       string `json:"user_id"`
	UserName     string `json:"user_name"`
	UserEmail    string `json:"user_email"`
	CompanyID    string `json:"company_id,omitempty"`
	CompanyName  string `json:"company_name,omitempty"`
	Unread       int    `json:"unread"`
	LastActivity string `json:"last_activity_at"`
	Created      string `json:"created_at"`
}

type supportMessageRow struct {
	ID         string `json:"id"`
	FromAdmin  bool   `json:"from_admin"`
	Body       string `json:"body"`
	AuthorName string `json:"author_name"`
	ReadAt     string `json:"read_at,omitempty"`
	Created    string `json:"created_at"`
}

type supportTicketList struct {
	Tickets []supportTicketRow `json:"tickets"`
	Total   int                `json:"total"`
	Page    int                `json:"page"`
	PerPage int                `json:"per_page"`
}

type supportThread struct {
	Ticket   supportTicketRow    `json:"ticket"`
	Messages []supportMessageRow `json:"messages"`
}

/* -------------------------------------------------------------------------
 * Staff desk
 * ---------------------------------------------------------------------- */

func (s *Service) authenticateStaff(e *core.RequestEvent) (*accessCall, error) {
	principal, err := s.policy.AuthenticateRequest(s.app, e)
	if err != nil {
		return nil, access.ToAPIError(e, err)
	}
	if principal.Kind != access.ActorStaff {
		return nil, e.NotFoundError("The requested resource wasn't found.", nil)
	}
	user, err := s.app.FindRecordById(auth.CollectionUsers, principal.ActorID)
	if err != nil {
		return nil, e.UnauthorizedError("Authentication is required.", nil)
	}
	return &accessCall{principal: principal, user: user}, nil
}

type accessCall struct {
	principal *access.Principal
	user      *core.Record
}

func (s *Service) handleSupportList(e *core.RequestEvent) error {
	if !s.supportEnabled() {
		return e.NotFoundError("The requested resource wasn't found.", nil)
	}
	call, err := s.authenticateStaff(e)
	if err != nil {
		return err
	}
	records, err := s.app.FindRecordsByFilter(CollectionSupportTickets, "user = {:user}", "-last_activity_at", 0, 0,
		dbx.Params{"user": call.user.Id})
	if err != nil {
		return e.InternalServerError("Couldn't load support tickets.", err)
	}
	out := supportTicketList{Tickets: make([]supportTicketRow, 0, len(records)), Total: len(records), Page: 1, PerPage: len(records)}
	for _, ticket := range records {
		row := s.ticketRow(ticket)
		var unread int
		_ = s.app.DB().NewQuery(`
			SELECT COUNT(*) FROM support_ticket_messages
			WHERE support_ticket = {:ticket} AND from_admin = 1 AND read_at = ''
		`).Bind(dbx.Params{"ticket": ticket.Id}).Row(&unread)
		row.Unread = unread
		out.Tickets = append(out.Tickets, row)
	}
	return e.JSON(http.StatusOK, out)
}

func (s *Service) ticketRow(ticket *core.Record) supportTicketRow {
	row := supportTicketRow{
		ID:           ticket.Id,
		Subject:      ticket.GetString("subject"),
		Type:         ticket.GetString("type"),
		TypeLabel:    supportTypes[ticket.GetString("type")],
		Status:       ticket.GetString("status"),
		StatusLabel:  supportStatuses[ticket.GetString("status")],
		UserID:       ticket.GetString("user"),
		CompanyID:    ticket.GetString("company"),
		LastActivity: dateText(ticket.GetDateTime("last_activity_at")),
		Created:      dateText(ticket.GetDateTime("created")),
	}
	if user, err := s.app.FindRecordById(auth.CollectionUsers, row.UserID); err == nil {
		row.UserName, row.UserEmail = user.GetString("name"), user.Email()
	}
	if row.CompanyID != "" {
		if company, err := s.app.FindRecordById(auth.CollectionCompanies, row.CompanyID); err == nil {
			row.CompanyName = company.GetString("name")
		}
	}
	return row
}

func (s *Service) handleSupportCreate(e *core.RequestEvent) error {
	if !s.supportEnabled() {
		return e.NotFoundError("The requested resource wasn't found.", nil)
	}
	call, err := s.authenticateStaff(e)
	if err != nil {
		return err
	}
	var body struct {
		Subject string `json:"subject"`
		Type    string `json:"type"`
		Body    string `json:"body"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return err
	}
	subject, ok := textField(body.Subject, 150, true)
	fields := map[string][]string{}
	if !ok || !headerSafe(subject) {
		fields["subject"] = []string{"The subject is required and may not contain line breaks."}
	}
	if _, ok := supportTypes[body.Type]; !ok {
		fields["type"] = []string{"The selected type is invalid."}
	}
	messageBody, ok := textField(body.Body, 5000, true)
	if !ok || hasControl(messageBody) {
		fields["body"] = []string{"The message is required."}
	}
	if len(fields) != 0 {
		return validationError(e, fields)
	}
	companyID := ""
	if current := call.user.GetString("current_company"); current != "" {
		if company, err := s.app.FindRecordById(auth.CollectionCompanies, current); err == nil && auth.IsCompanyActive(company) {
			companyID = company.Id
		}
	}
	var ticketID string
	err = s.app.RunInTransaction(func(tx core.App) error {
		col, err := tx.FindCollectionByNameOrId(CollectionSupportTickets)
		if err != nil {
			return err
		}
		ticket := core.NewRecord(col)
		ticket.Set("user", call.user.Id)
		ticket.Set("company", companyID)
		ticket.Set("subject", subject)
		ticket.Set("type", body.Type)
		ticket.Set("status", "open")
		ticket.Set("last_activity_at", s.opts.Now().UTC())
		if err := tx.Save(ticket); err != nil {
			return err
		}
		ticketID = ticket.Id
		message, err := addSupportMessage(tx, ticket.Id, call.user.Id, false, messageBody, s.opts.Now())
		if err != nil {
			return err
		}
		return s.notifyAdmins(tx, ticket, message.Id, true)
	})
	if err != nil {
		return e.InternalServerError("Couldn't open the support ticket.", err)
	}
	ticket, err := s.app.FindRecordById(CollectionSupportTickets, ticketID)
	if err != nil {
		return e.InternalServerError("Couldn't reload the support ticket.", err)
	}
	return e.JSON(http.StatusCreated, s.ticketRow(ticket))
}

func addSupportMessage(tx core.App, ticketID, userID string, fromAdmin bool, body string, now time.Time) (*core.Record, error) {
	col, err := tx.FindCollectionByNameOrId(CollectionSupportMessages)
	if err != nil {
		return nil, err
	}
	message := core.NewRecord(col)
	message.Set("support_ticket", ticketID)
	if userID != "" {
		message.Set("user", userID)
	}
	message.Set("from_admin", fromAdmin)
	message.Set("body", body)
	if err := tx.Save(message); err != nil {
		return nil, err
	}
	return message, nil
}

func (s *Service) handleSupportShow(e *core.RequestEvent) error {
	if !s.supportEnabled() {
		return e.NotFoundError("The requested resource wasn't found.", nil)
	}
	call, err := s.authenticateStaff(e)
	if err != nil {
		return err
	}
	ticket, err := s.app.FindRecordById(CollectionSupportTickets, e.Request.PathValue("id"))
	if err != nil || ticket.GetString("user") != call.user.Id {
		return e.NotFoundError("The requested ticket wasn't found.", nil)
	}
	if err := s.markRead(ticket.Id, true); err != nil {
		return e.InternalServerError("Couldn't mark the ticket read.", err)
	}
	thread, err := s.thread(ticket)
	if err != nil {
		return e.InternalServerError("Couldn't load the ticket.", err)
	}
	return e.JSON(http.StatusOK, thread)
}

func (s *Service) handleSupportReply(e *core.RequestEvent) error {
	if !s.supportEnabled() {
		return e.NotFoundError("The requested resource wasn't found.", nil)
	}
	call, err := s.authenticateStaff(e)
	if err != nil {
		return err
	}
	ticket, err := s.app.FindRecordById(CollectionSupportTickets, e.Request.PathValue("id"))
	if err != nil || ticket.GetString("user") != call.user.Id {
		return e.NotFoundError("The requested ticket wasn't found.", nil)
	}
	body, err := s.replyBody(e)
	if err != nil {
		return err
	}
	err = s.app.RunInTransaction(func(tx core.App) error {
		message, err := addSupportMessage(tx, ticket.Id, call.user.Id, false, body, s.opts.Now())
		if err != nil {
			return err
		}
		live, err := tx.FindRecordById(CollectionSupportTickets, ticket.Id)
		if err != nil {
			return err
		}
		live.Set("status", "open")
		live.Set("last_activity_at", s.opts.Now().UTC())
		if err := tx.Save(live); err != nil {
			return err
		}
		return s.notifyAdmins(tx, live, message.Id, false)
	})
	if err != nil {
		return e.InternalServerError("Couldn't send the reply.", err)
	}
	updated, _ := s.app.FindRecordById(CollectionSupportTickets, ticket.Id)
	thread, err := s.thread(updated)
	if err != nil {
		return e.InternalServerError("Couldn't load the ticket.", err)
	}
	return e.JSON(http.StatusOK, thread)
}

func (s *Service) replyBody(e *core.RequestEvent) (string, error) {
	var body struct {
		Body string `json:"body"`
	}
	if err := decodeStrictJSON(e, &body); err != nil {
		return "", err
	}
	text, ok := textField(body.Body, 5000, true)
	if !ok || hasControl(text) {
		return "", validationError(e, map[string][]string{"body": {"The message is required."}})
	}
	return text, nil
}

func (s *Service) markRead(ticketID string, adminMessages bool) error {
	flag := 0
	if adminMessages {
		flag = 1
	}
	_, err := s.app.DB().NewQuery(`
		UPDATE support_ticket_messages SET read_at = {:now}
		WHERE support_ticket = {:ticket} AND from_admin = {:admin} AND read_at = ''
	`).Bind(dbx.Params{
		"now":    s.opts.Now().UTC().Format(types.DefaultDateLayout),
		"ticket": ticketID,
		"admin":  flag,
	}).Execute()
	return err
}

func (s *Service) thread(ticket *core.Record) (supportThread, error) {
	out := supportThread{Ticket: s.ticketRow(ticket), Messages: []supportMessageRow{}}
	records, err := s.app.FindRecordsByFilter(CollectionSupportMessages, "support_ticket = {:ticket}", "created", 0, 0,
		dbx.Params{"ticket": ticket.Id})
	if err != nil {
		return out, err
	}
	for _, message := range records {
		row := supportMessageRow{
			ID:        message.Id,
			FromAdmin: message.GetBool("from_admin"),
			Body:      message.GetString("body"),
			ReadAt:    dateText(message.GetDateTime("read_at")),
			Created:   dateText(message.GetDateTime("created")),
		}
		if row.FromAdmin {
			row.AuthorName = "Support"
		} else if author, err := s.app.FindRecordById(auth.CollectionUsers, message.GetString("user")); err == nil {
			row.AuthorName = author.GetString("name")
		}
		out.Messages = append(out.Messages, row)
	}
	return out, nil
}

func (s *Service) notifyAdmins(tx core.App, ticket *core.Record, messageID string, isNew bool) error {
	admins, err := tx.FindRecordsByFilter(auth.CollectionUsers, "site_admin = true && active = true && disabled_at = '' && verified = true", "created", 0, 0)
	if err != nil {
		return err
	}
	if len(admins) == 0 {
		return nil
	}
	owner, err := tx.FindRecordById(auth.CollectionUsers, ticket.GetString("user"))
	if err != nil {
		return err
	}
	subject := fmt.Sprintf("New reply on ticket #%s — %s", ticket.Id, ticket.GetString("subject"))
	if isNew {
		subject = fmt.Sprintf("New support ticket #%s (%s)", ticket.Id, supportTypes[ticket.GetString("type")])
	}
	text := fmt.Sprintf("Ticket: %s\nFrom: %s <%s>\n\n", ticket.GetString("subject"), owner.GetString("name"), owner.Email())
	message, err := tx.FindRecordById(CollectionSupportMessages, messageID)
	if err != nil {
		return err
	}
	text += message.GetString("body")
	link := strings.TrimRight(s.app.Settings().Meta.AppURL, "/") + "/admin/support/" + ticket.Id
	text += "\n\nOpen the ticket: " + link
	for _, admin := range admins {
		if _, err := jobs.Enqueue(tx, jobs.Outbox, jobs.Intent{
			Kind:      SupportAdminMailKind,
			DedupeKey: "support:" + messageID + ":admin:" + admin.Id,
			Payload: supportNotification{
				Recipient:      admin.Email(),
				RecipientID:    admin.Id,
				TicketID:       ticket.Id,
				MessageID:      messageID,
				RecipientAdmin: true,
				Subject:        subject,
				Text:           text,
			},
		}); err != nil && !errors.Is(err, jobs.ErrDedupeConflict) {
			return err
		}
	}
	return nil
}

func (s *Service) notifyOwner(tx core.App, ticket *core.Record, messageID string) error {
	owner, err := tx.FindRecordById(auth.CollectionUsers, ticket.GetString("user"))
	if err != nil {
		return err
	}
	message, err := tx.FindRecordById(CollectionSupportMessages, messageID)
	if err != nil {
		return err
	}
	link := strings.TrimRight(s.app.Settings().Meta.AppURL, "/") + "/support/" + ticket.Id
	text := message.GetString("body") + "\n\nView the ticket: " + link
	_, err = jobs.Enqueue(tx, jobs.Outbox, jobs.Intent{
		Kind:      SupportOwnerMailKind,
		DedupeKey: "support:" + messageID + ":owner:" + owner.Id,
		Payload: supportNotification{
			Recipient:   owner.Email(),
			RecipientID: owner.Id,
			TicketID:    ticket.Id,
			MessageID:   messageID,
			Subject:     "Re: your support ticket — " + ticket.GetString("subject"),
			Text:        text,
		},
	})
	if errors.Is(err, jobs.ErrDedupeConflict) {
		return nil
	}
	return err
}

/* -------------------------------------------------------------------------
 * Admin console
 * ---------------------------------------------------------------------- */

func (s *Service) handleAdminSupportList(e *core.RequestEvent) error {
	if _, err := s.authorize(e); err != nil {
		return err
	}
	q := strings.TrimSpace(e.Request.URL.Query().Get("q"))
	status := strings.TrimSpace(e.Request.URL.Query().Get("status"))
	page, _ := strconv.Atoi(e.Request.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	where := "1 = 1"
	params := dbx.Params{}
	if supportStatuses[status] != "" {
		where += " AND t.status = {:status}"
		params["status"] = status
	}
	if q != "" {
		where += " AND (t.subject LIKE {:like} OR u.name LIKE {:like} OR u.email LIKE {:like})"
		params["like"] = "%" + q + "%"
	}
	var total int
	if err := s.app.DB().NewQuery(`
		SELECT COUNT(*) FROM support_tickets t LEFT JOIN users u ON u.id = t.user WHERE ` + where).
		Bind(params).Row(&total); err != nil {
		return e.InternalServerError("Couldn't count support tickets.", err)
	}
	var ids []struct {
		ID string `db:"id"`
	}
	params["limit"] = supportPerPage
	params["offset"] = (page - 1) * supportPerPage
	if err := s.app.DB().NewQuery(`
		SELECT t.id FROM support_tickets t LEFT JOIN users u ON u.id = t.user
		WHERE ` + where + `
		ORDER BY CASE WHEN t.status = 'open' THEN 0 ELSE 1 END, t.last_activity_at DESC
		LIMIT {:limit} OFFSET {:offset}`).Bind(params).All(&ids); err != nil {
		return e.InternalServerError("Couldn't load support tickets.", err)
	}
	out := supportTicketList{Tickets: make([]supportTicketRow, 0, len(ids)), Total: total, Page: page, PerPage: supportPerPage}
	for _, item := range ids {
		ticket, err := s.app.FindRecordById(CollectionSupportTickets, item.ID)
		if err != nil {
			continue
		}
		row := s.ticketRow(ticket)
		var unread int
		_ = s.app.DB().NewQuery(`
			SELECT COUNT(*) FROM support_ticket_messages
			WHERE support_ticket = {:ticket} AND from_admin = 0 AND read_at = ''
		`).Bind(dbx.Params{"ticket": ticket.Id}).Row(&unread)
		row.Unread = unread
		out.Tickets = append(out.Tickets, row)
	}
	return e.JSON(http.StatusOK, out)
}

func (s *Service) handleAdminSupportShow(e *core.RequestEvent) error {
	if _, err := s.authorize(e); err != nil {
		return err
	}
	ticket, err := s.app.FindRecordById(CollectionSupportTickets, e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested ticket wasn't found.", nil)
	}
	if err := s.markRead(ticket.Id, false); err != nil {
		return e.InternalServerError("Couldn't mark the ticket read.", err)
	}
	thread, err := s.thread(ticket)
	if err != nil {
		return e.InternalServerError("Couldn't load the ticket.", err)
	}
	return e.JSON(http.StatusOK, thread)
}

func (s *Service) handleAdminSupportReply(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	ticket, err := s.app.FindRecordById(CollectionSupportTickets, e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested ticket wasn't found.", nil)
	}
	body, err := s.replyBody(e)
	if err != nil {
		return err
	}
	err = s.app.RunInTransaction(func(tx core.App) error {
		message, err := addSupportMessage(tx, ticket.Id, call.user.Id, true, body, s.opts.Now())
		if err != nil {
			return err
		}
		live, err := tx.FindRecordById(CollectionSupportTickets, ticket.Id)
		if err != nil {
			return err
		}
		live.Set("status", "answered")
		live.Set("last_activity_at", s.opts.Now().UTC())
		if err := tx.Save(live); err != nil {
			return err
		}
		if err := s.notifyOwner(tx, live, message.Id); err != nil {
			return err
		}
		return s.recordAdminEventOn(tx, e, "support_ticket_replied", live.GetString("company"), live.GetString("user"), live.GetString("subject"), map[string]any{
			"actor":     call.user.Email(),
			"ticket_id": live.Id,
		})
	})
	if err != nil {
		return e.InternalServerError("Couldn't send the reply.", err)
	}
	updated, _ := s.app.FindRecordById(CollectionSupportTickets, ticket.Id)
	thread, err := s.thread(updated)
	if err != nil {
		return e.InternalServerError("Couldn't load the ticket.", err)
	}
	return e.JSON(http.StatusOK, thread)
}

func (s *Service) handleAdminSupportResolve(e *core.RequestEvent) error {
	call, err := s.authorize(e)
	if err != nil {
		return err
	}
	ticket, err := s.app.FindRecordById(CollectionSupportTickets, e.Request.PathValue("id"))
	if err != nil {
		return e.NotFoundError("The requested ticket wasn't found.", nil)
	}
	err = s.app.RunInTransaction(func(tx core.App) error {
		live, err := tx.FindRecordById(CollectionSupportTickets, ticket.Id)
		if err != nil {
			return err
		}
		live.Set("status", "resolved")
		live.Set("last_activity_at", s.opts.Now().UTC())
		if err := tx.Save(live); err != nil {
			return err
		}
		return s.recordAdminEventOn(tx, e, "support_ticket_resolved", live.GetString("company"), live.GetString("user"), live.GetString("subject"), map[string]any{
			"actor":     call.user.Email(),
			"ticket_id": live.Id,
		})
	})
	if err != nil {
		return e.InternalServerError("Couldn't resolve the ticket.", err)
	}
	updated, _ := s.app.FindRecordById(CollectionSupportTickets, ticket.Id)
	thread, err := s.thread(updated)
	if err != nil {
		return e.InternalServerError("Couldn't load the ticket.", err)
	}
	return e.JSON(http.StatusOK, thread)
}

/* -------------------------------------------------------------------------
 * Durable support mail
 * ---------------------------------------------------------------------- */

type supportNotification struct {
	Recipient      string `json:"recipient"`
	RecipientID    string `json:"recipient_id"`
	TicketID       string `json:"ticket_id"`
	MessageID      string `json:"message_id"`
	RecipientAdmin bool   `json:"recipient_admin"`
	Subject        string `json:"subject"`
	Text           string `json:"text"`
}

func (s *Service) sendSupportMail(ctx context.Context, lease *jobs.Lease) error {
	if s.opts.Mailer == nil {
		return jobs.ErrPermanent
	}
	var note supportNotification
	if err := json.Unmarshal(lease.Work().Payload, &note); err != nil {
		return jobs.ErrPermanent
	}
	message, err := s.app.FindRecordById(CollectionSupportMessages, note.MessageID)
	if err != nil {
		return lease.RecordDelivery("rechecked:message-missing")
	}
	ticket, err := s.app.FindRecordById(CollectionSupportTickets, note.TicketID)
	if err != nil {
		return lease.RecordDelivery("rechecked:ticket-missing")
	}
	recipient, err := s.app.FindRecordById(auth.CollectionUsers, note.RecipientID)
	if err != nil || !auth.IsStaffEligible(recipient) {
		return lease.RecordDelivery("rechecked:ineligible-recipient")
	}
	if !strings.EqualFold(recipient.Email(), note.Recipient) {
		return lease.RecordDelivery("rechecked:recipient-changed")
	}
	if note.RecipientAdmin {
		if !recipient.GetBool("site_admin") || message.GetBool("from_admin") {
			return lease.RecordDelivery("rechecked:no-longer-admin")
		}
	} else {
		if ticket.GetString("user") != recipient.Id || !message.GetBool("from_admin") {
			return lease.RecordDelivery("rechecked:no-longer-owner")
		}
	}
	if !headerSafe(note.Subject) {
		return jobs.ErrPermanent
	}
	return s.opts.Mailer.SendAlertMail(ctx, lease, maintenance.Alert{
		Recipient: note.Recipient,
		Subject:   note.Subject,
		Text:      note.Text,
	})
}

// WorkspaceSupport exposes the current staff user's unread admin reply count.
// The workspace route authenticates the user before passing their ID.
func (s *Service) WorkspaceSupport(userID string) (bool, int) {
	if !s.supportEnabled() {
		return false, 0
	}
	var unread int
	_ = s.app.DB().NewQuery(`
		SELECT COUNT(*) FROM support_ticket_messages message
		JOIN support_tickets ticket ON ticket.id = message.support_ticket
		WHERE ticket.user = {:user} AND message.from_admin = TRUE AND message.read_at = ''
	`).Bind(dbx.Params{"user": userID}).Row(&unread)
	return true, unread
}
