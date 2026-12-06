package admin_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/admin"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/maintenance"
)

type ticketJSON struct {
	ID          string `json:"id"`
	Subject     string `json:"subject"`
	Type        string `json:"type"`
	Status      string `json:"status"`
	UserID      string `json:"user_id"`
	CompanyID   string `json:"company_id"`
	Unread      int    `json:"unread"`
	UserName    string `json:"user_name"`
	CompanyName string `json:"company_name"`
}

type threadJSON struct {
	Ticket   ticketJSON `json:"ticket"`
	Messages []struct {
		ID        string `json:"id"`
		FromAdmin bool   `json:"from_admin"`
		Body      string `json:"body"`
		ReadAt    string `json:"read_at"`
	} `json:"messages"`
}

func TestSupportTicketLifecycleOwnershipAndNotifications(t *testing.T) {
	env := newEnv(t)

	// Opening a ticket records the ticket owner/company and queues one durable
	// email per active site admin.
	payload := env.expect(http.MethodPost, "/api/lineledger/support",
		`{"subject":"Invoices will not email","type":"bug","body":"When I click send nothing happens."}`,
		env.ownerTk, http.StatusCreated)
	ticket := decode[ticketJSON](t, payload)
	if ticket.UserID != env.owner.Id || ticket.CompanyID != env.company.Id || ticket.Status != "open" || ticket.Type != "bug" {
		t.Fatalf("created ticket = %+v", ticket)
	}
	if env.count("ll_outbox", "kind = '"+admin.SupportAdminMailKind+"' AND dedupe_key LIKE '%admin:"+env.admin.Id+"%'") != 1 {
		t.Fatal("opening a ticket did not queue exactly one admin notification")
	}
	if env.count("ll_outbox", "kind = '"+admin.SupportAdminMailKind+"' AND payload LIKE '%When I click send%'") != 1 {
		t.Fatal("admin notification does not carry the ticket body")
	}

	// The owner sees only their own ticket.
	var list struct {
		Tickets []ticketJSON `json:"tickets"`
	}
	payload = env.expect(http.MethodGet, "/api/lineledger/support", "", env.ownerTk, http.StatusOK)
	if err := json.Unmarshal(payload, &list); err != nil || len(list.Tickets) != 1 {
		t.Fatalf("owner ticket list = %s", payload)
	}
	other, otherTk := env.staff("Other Owner", "other@example.test", false, true)
	env.member(env.company, other, auth.RoleOwner, nil)
	env.expect(http.MethodGet, "/api/lineledger/support/"+ticket.ID, "", otherTk, http.StatusNotFound)
	env.expect(http.MethodPost, "/api/lineledger/support/"+ticket.ID+"/reply", `{"body":"hijack"}`, otherTk, http.StatusNotFound)

	// An admin reply moves the ticket to answered and queues the owner email.
	payload = env.expect(http.MethodPost, "/api/lineledger/admin/support/"+ticket.ID+"/reply",
		`{"body":"Try re-sending — we pushed a fix."}`, env.adminTk, http.StatusOK)
	thread := decode[threadJSON](t, payload)
	if thread.Ticket.Status != "answered" || len(thread.Messages) != 2 || !thread.Messages[1].FromAdmin {
		t.Fatalf("answered thread = %+v", thread)
	}
	if env.count("ll_outbox", "kind = '"+admin.SupportOwnerMailKind+"' AND payload LIKE '%pushed a fix%'") != 1 {
		t.Fatal("admin reply did not queue an owner notification")
	}

	const navigation = "/api/lineledger/companies/acme/navigation"
	workspace := func(token string) struct {
		SupportUnread int `json:"support_unread"`
	} {
		return decode[struct {
			SupportUnread int `json:"support_unread"`
		}](t, env.expect(http.MethodGet, navigation, "", token, http.StatusOK))
	}
	if own, foreign := workspace(env.ownerTk).SupportUnread, workspace(otherTk).SupportUnread; own != 1 || foreign != 0 {
		t.Fatalf("workspace unread count: owner = %d, other member = %d", own, foreign)
	}

	// The owner opening the ticket clears the unread badge.
	payload = env.expect(http.MethodGet, "/api/lineledger/support/"+ticket.ID, "", env.ownerTk, http.StatusOK)
	thread = decode[threadJSON](t, payload)
	if thread.Ticket.Unread != 0 {
		t.Fatalf("owner unread after opening = %d", thread.Ticket.Unread)
	}
	if got := workspace(env.ownerTk).SupportUnread; got != 0 {
		t.Fatalf("workspace unread after opening = %d", got)
	}

	// The owner's reply reopens it and notifies admins again.
	env.expect(http.MethodPost, "/api/lineledger/support/"+ticket.ID+"/reply", `{"body":"Still broken for me."}`, env.ownerTk, http.StatusOK)
	if env.find("support_tickets", ticket.ID).GetString("status") != "open" {
		t.Fatal("owner reply did not reopen the ticket")
	}

	// Admin queue and detail; resolve; event attributed.
	payload = env.expect(http.MethodGet, "/api/lineledger/admin/support", "", env.adminTk, http.StatusOK)
	if !strings.Contains(string(payload), "Invoices will not email") {
		t.Fatalf("admin queue = %s", payload)
	}
	env.expect(http.MethodPost, "/api/lineledger/admin/support/"+ticket.ID+"/resolve", "", env.adminTk, http.StatusOK)
	if env.find("support_tickets", ticket.ID).GetString("status") != "resolved" {
		t.Fatal("resolve did not set the status")
	}
	if env.count("security_events", "event = 'support_ticket_resolved' AND user = '"+env.owner.Id+"'") != 1 {
		t.Fatal("resolve was not audited")
	}

	// Staff text is stored and returned as plain text; HTML is never executed by
	// the API contract. Header injection in the subject is rejected.
	htmlBody := `<script>alert("x")</script><b>bold</b>`
	payload = env.expect(http.MethodPost, "/api/lineledger/support",
		`{"subject":"HTML probe","type":"general","body":`+quote(htmlBody)+`}`, env.ownerTk, http.StatusCreated)
	probe := decode[ticketJSON](t, payload)
	payload = env.expect(http.MethodGet, "/api/lineledger/support/"+probe.ID, "", env.ownerTk, http.StatusOK)
	probeThread := decode[threadJSON](t, payload)
	if len(probeThread.Messages) != 1 || probeThread.Messages[0].Body != htmlBody {
		t.Fatalf("HTML probe body changed: %s", payload)
	}
	status, _ := env.do(http.MethodPost, "/api/lineledger/support",
		`{"subject":"Hello\r\nBcc: evil@example.test","type":"general","body":"body"}`, env.ownerTk)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("header-injection subject status = %d", status)
	}
}

func TestSupportRoutesRefuseAnonymousCallers(t *testing.T) {
	env := newEnv(t)
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/lineledger/support"},
		{http.MethodPost, "/api/lineledger/support"},
		{http.MethodGet, "/api/lineledger/support/any"},
		{http.MethodPost, "/api/lineledger/support/any/reply"},
	} {
		status, _ := env.do(route.method, route.path, `{}`, "")
		if status != http.StatusUnauthorized {
			t.Fatalf("%s %s = %d, want 401", route.method, route.path, status)
		}
	}
}

func TestSupportDeskClosedForStaffButAdminCanStillRead(t *testing.T) {
	env := newEnvWithSupport(t, false)
	ticket := env.save("support_tickets", map[string]any{
		"user": env.owner.Id, "company": env.company.Id, "subject": "Existing ticket",
		"type": "general", "status": "open", "last_activity_at": nowUTC(),
	})
	env.expect(http.MethodGet, "/api/lineledger/support", "", env.ownerTk, http.StatusNotFound)
	env.expect(http.MethodGet, "/api/lineledger/support/"+ticket.Id, "", env.ownerTk, http.StatusNotFound)
	nav := env.expect(http.MethodGet, "/api/lineledger/companies/acme/navigation", "", env.ownerTk, http.StatusOK)
	if !strings.Contains(string(nav), `"support_enabled":false`) {
		t.Fatalf("navigation advertises disabled support: %s", nav)
	}
	env.expect(http.MethodGet, "/api/lineledger/admin/support/"+ticket.Id, "", env.adminTk, http.StatusOK)
}

func TestSupportMailRechecksTheRecipientAtSend(t *testing.T) {
	env := newEnv(t)
	stub := &stubMailer{}
	service := admin.New(env.app, env.policy, admin.Settings{Mailer: stub, SupportEnabled: boolPtr(true)})
	if err := jobs.Bind(env.app, 1, service.Hooks()...); err != nil {
		t.Fatal(err)
	}
	env.expect(http.MethodPost, "/api/lineledger/support", `{"subject":"Notify me","type":"general","body":"Body"}`, env.ownerTk, http.StatusCreated)
	router, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.app.OnServe().Trigger(&core.ServeEvent{App: env.app, Router: router}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(stub.alerts()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("admin notification was not delivered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := stub.alerts()[0]; got.Recipient != env.admin.Email() {
		t.Fatalf("notification recipient = %q", got.Recipient)
	}

	// Disabling the admin after the intent was queued makes delivery a no-op.
	stub.reset()
	env.expect(http.MethodPost, "/api/lineledger/support", `{"subject":"Second","type":"general","body":"Body"}`, env.ownerTk, http.StatusCreated)
	env.admin.Set("site_admin", false)
	if err := env.app.Save(env.admin); err != nil {
		t.Fatal(err)
	}
	if err := env.app.OnServe().Trigger(&core.ServeEvent{App: env.app, Router: router}); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(10 * time.Second)
	for {
		rows, err := env.app.FindRecordsByFilter(string(jobs.Outbox), "kind = {:kind} && state = {:state}", "", 0, 0,
			dbx.Params{"kind": admin.SupportAdminMailKind, "state": "delivered"})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("delivered notifications = %d", len(rows))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(stub.alerts()) != 0 {
		t.Fatalf("mailer was called for an ineligible admin: %+v", stub.alerts())
	}
}

type stubMailer struct {
	mu   sync.Mutex
	sent []maintenance.Alert
}

func (s *stubMailer) SendAlertMail(_ context.Context, _ *jobs.Lease, alert maintenance.Alert) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, alert)
	return nil
}

func (s *stubMailer) alerts() []maintenance.Alert {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]maintenance.Alert(nil), s.sent...)
}

func (s *stubMailer) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = nil
}

func boolPtr(value bool) *bool { return &value }

func quote(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
