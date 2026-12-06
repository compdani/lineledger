package maintenance

import (
	"bufio"
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/jobs"
	"github.com/compdani/lineledger/internal/ledger"
)

type timeOffMailFixture struct {
	app      core.App
	company  *core.Record
	user     *core.Record
	employee *core.Record
	request  *core.Record
}

func newTimeOffMailFixture(t *testing.T) *timeOffMailFixture {
	t.Helper()
	app := maintenanceApp(t)
	companies, _ := app.FindCollectionByNameOrId(auth.CollectionCompanies)
	company := core.NewRecord(companies)
	company.Set("name", "Notice Books")
	company.Set("slug", "notice-books")
	company.Set("currency_code", "USD")
	company.Set("fiscal_year_start_month", 1)
	company.Set("timezone", "UTC")
	company.Set("active", true)
	company.Set("setup_completed_at", time.Now().UTC())
	company.Set("features_payroll", true)
	company.Set("brand_name", "Notice Brand")
	if err := app.Save(company); err != nil {
		t.Fatal(err)
	}

	users, _ := app.FindCollectionByNameOrId(auth.CollectionUsers)
	user := core.NewRecord(users)
	user.Set("name", "Payroll Pat")
	user.SetEmail("pat@example.test")
	user.SetPassword("CorrectHorseBattery9!")
	user.Set("active", true)
	user.Set("locale", "en")
	user.SetVerified(true)
	if err := app.Save(user); err != nil {
		t.Fatal(err)
	}
	addTimeOffMembership(t, app, company, user, []auth.Section{auth.SectionPayroll})

	contacts, _ := app.FindCollectionByNameOrId("contacts")
	employee := core.NewRecord(contacts)
	employee.Set("public_id", 1001)
	employee.Set("company", company.Id)
	employee.Set("display_name", "Employee Eve")
	employee.Set("email", "eve@example.test")
	employee.Set("is_employee", true)
	employee.Set("is_active", true)
	if err := app.Save(employee); err != nil {
		t.Fatal(err)
	}
	policies, _ := app.FindCollectionByNameOrId("time_off_policies")
	policy := core.NewRecord(policies)
	policy.Set("public_id", 1002)
	policy.Set("company", company.Id)
	policy.Set("name", "Vacation")
	policy.Set("code", "vacation_hours")
	policy.Set("category", "vacation")
	policy.Set("unit", "hours")
	policy.Set("accrual_method", "manual")
	policy.Set("rate_hundredths", 0)
	policy.Set("is_active", true)
	if err := app.Save(policy); err != nil {
		t.Fatal(err)
	}
	requests, _ := app.FindCollectionByNameOrId(ledger.CollectionTimeOffRequests)
	request := core.NewRecord(requests)
	request.Set("public_id", 1003)
	request.Set("company", company.Id)
	request.Set("contact", employee.Id)
	request.Set("policy", policy.Id)
	request.Set("start_date", "2026-07-06")
	request.Set("end_date", "2026-07-07")
	request.Set("hours_per_day", "8.00")
	request.Set("total_hours", "16.00")
	request.Set("status", "manager_approved")
	request.Set("manager_decided_by_user", user.Id)
	request.Set("manager_decided_at", time.Now().UTC())
	if err := app.Save(request); err != nil {
		t.Fatal(err)
	}
	return &timeOffMailFixture{app: app, company: company, user: user, employee: employee, request: request}
}

func addTimeOffMembership(t *testing.T, app core.App, company, user *core.Record, sections []auth.Section) *core.Record {
	t.Helper()
	col, _ := app.FindCollectionByNameOrId(auth.CollectionCompanyMembers)
	membership := core.NewRecord(col)
	membership.Set("company", company.Id)
	membership.Set("user", user.Id)
	membership.Set("role", string(auth.RoleCustom))
	membership.Set("sections", sections)
	membership.Set("active", true)
	if err := app.Save(membership); err != nil {
		t.Fatal(err)
	}
	return membership
}

func enqueueTimeOffMail(t *testing.T, f *timeOffMailFixture, kind, dedupe string, payload ledger.TimeOffNoticePayload) string {
	t.Helper()
	receipt, err := jobs.Enqueue(f.app, jobs.Outbox, jobs.Intent{
		CompanyID: f.company.Id, Kind: kind, DedupeKey: dedupe, Payload: payload,
	})
	if err != nil {
		t.Fatal(err)
	}
	return receipt.ID
}

func runTimeOffMailWorker(t *testing.T, f *timeOffMailFixture) {
	t.Helper()
	service := New(f.app, Settings{})
	if err := service.Bind(); err != nil {
		t.Fatal(err)
	}
	if err := f.app.OnServe().Trigger(&core.ServeEvent{App: f.app}); err != nil {
		t.Fatal(err)
	}
}

func waitTimeOffOutboxState(t *testing.T, app core.App, id, want string) *core.Record {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		row, err := app.FindRecordById(string(jobs.Outbox), id)
		if err != nil {
			t.Fatal(err)
		}
		if row.GetString("state") == want {
			return row
		}
		if row.GetString("state") == "failed" && want != "failed" {
			t.Fatalf("outbox state failed: %s", row.GetString("last_error"))
		}
		if time.Now().After(deadline) {
			t.Fatalf("outbox state = %q, want %q (last error %q)", row.GetString("state"), want, row.GetString("last_error"))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTimeOffNoticesCancelForRevokedInactiveOrPayrolllessRecipients(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(t *testing.T, f *timeOffMailFixture)
	}{
		{"revoked membership", func(t *testing.T, f *timeOffMailFixture) {
			membership, err := f.app.FindFirstRecordByFilter(auth.CollectionCompanyMembers,
				"company = {:company} && user = {:user}", dbx.Params{"company": f.company.Id, "user": f.user.Id})
			if err != nil {
				t.Fatal(err)
			}
			membership.Set("revoked_at", time.Now().UTC())
			if err := f.app.Save(membership); err != nil {
				t.Fatal(err)
			}
		}},
		{"inactive user", func(t *testing.T, f *timeOffMailFixture) {
			f.user.Set("active", false)
			if err := f.app.Save(f.user); err != nil {
				t.Fatal(err)
			}
		}},
		{"lost payroll section", func(t *testing.T, f *timeOffMailFixture) {
			membership, err := f.app.FindFirstRecordByFilter(auth.CollectionCompanyMembers,
				"company = {:company} && user = {:user}", dbx.Params{"company": f.company.Id, "user": f.user.Id})
			if err != nil {
				t.Fatal(err)
			}
			membership.Set("sections", []auth.Section{auth.SectionCustomers})
			if err := f.app.Save(membership); err != nil {
				t.Fatal(err)
			}
		}},
		{"payroll section disabled", func(t *testing.T, f *timeOffMailFixture) {
			setting, err := f.app.FindFirstRecordByFilter(auth.CollectionSiteSettings,
				"key = {:key}", dbx.Params{"key": access.SiteSettingDisabledSections})
			if err != nil {
				col, colErr := f.app.FindCollectionByNameOrId(auth.CollectionSiteSettings)
				if colErr != nil {
					t.Fatal(colErr)
				}
				setting = core.NewRecord(col)
				setting.Set("key", access.SiteSettingDisabledSections)
			}
			setting.Set("enabled", true)
			setting.Set("value", []string{"payroll"})
			if err := f.app.Save(setting); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newTimeOffMailFixture(t)
			test.mutate(t, f)
			id := enqueueTimeOffMail(t, f, ledger.TimeOffAwaitingOutboxKind,
				"awaiting:"+f.request.Id+":"+f.user.Id,
				ledger.TimeOffNoticePayload{RequestID: f.request.Id, UserID: f.user.Id})
			runTimeOffMailWorker(t, f)
			row := waitTimeOffOutboxState(t, f.app, id, "cancelled")
			if row.GetString("delivery_receipt") != "" {
				t.Fatalf("cancelled notice recorded a delivery: %q", row.GetString("delivery_receipt"))
			}
		})
	}
}

func TestTimeOffSubmittedNoticeCancelsWhenNotPendingOrRecipientLost(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(t *testing.T, f *timeOffMailFixture)
	}{
		{"request no longer pending", func(t *testing.T, f *timeOffMailFixture) {
			f.request.Set("status", "cancelled")
			if err := f.app.Save(f.request); err != nil {
				t.Fatal(err)
			}
		}},
		{"revoked membership", func(t *testing.T, f *timeOffMailFixture) {
			membership, err := f.app.FindFirstRecordByFilter(auth.CollectionCompanyMembers,
				"company = {:company} && user = {:user}", dbx.Params{"company": f.company.Id, "user": f.user.Id})
			if err != nil {
				t.Fatal(err)
			}
			membership.Set("revoked_at", time.Now().UTC())
			if err := f.app.Save(membership); err != nil {
				t.Fatal(err)
			}
		}},
		{"inactive user", func(t *testing.T, f *timeOffMailFixture) {
			f.user.Set("active", false)
			if err := f.app.Save(f.user); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newTimeOffMailFixture(t)
			f.request.Set("status", "pending")
			if err := f.app.Save(f.request); err != nil {
				t.Fatal(err)
			}
			test.mutate(t, f)
			id := enqueueTimeOffMail(t, f, ledger.TimeOffSubmittedOutboxKind,
				"submitted:"+f.request.Id+":"+f.user.Id,
				ledger.TimeOffNoticePayload{RequestID: f.request.Id, UserID: f.user.Id, Designated: true})
			runTimeOffMailWorker(t, f)
			row := waitTimeOffOutboxState(t, f.app, id, "cancelled")
			if row.GetString("delivery_receipt") != "" {
				t.Fatalf("cancelled notice recorded a delivery: %q", row.GetString("delivery_receipt"))
			}
		})
	}
}

func TestTimeOffSubmittedNoticeUsesLaravelText(t *testing.T) {
	f := newTimeOffMailFixture(t)
	f.request.Set("status", "pending")
	f.request.Set("employee_note", "Family trip")
	if err := f.app.Save(f.request); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	host, port, _ := net.SplitHostPort(listener.Addr().String())
	portN, _ := strconv.Atoi(port)
	f.app.Settings().SMTP.Enabled = true
	f.app.Settings().SMTP.Host = host
	f.app.Settings().SMTP.Port = portN
	f.app.Settings().Meta.SenderAddress = "sender@example.test"
	f.app.Settings().Meta.AppURL = "https://books.example.test"
	messages := make(chan string, 2)
	go acceptTimeOffMail(listener, messages)

	id := enqueueTimeOffMail(t, f, ledger.TimeOffSubmittedOutboxKind,
		"submitted:"+f.request.Id+":"+f.user.Id,
		ledger.TimeOffNoticePayload{RequestID: f.request.Id, UserID: f.user.Id, Designated: true})
	runTimeOffMailWorker(t, f)
	waitTimeOffOutboxState(t, f.app, id, "delivered")
	select {
	case message := <-messages:
		for _, part := range []string{
			"Subject: Employee Eve requested time off",
			"Employee Eve requested 16 hours of Vacation from 2026-07-06 to 2026-07-07.",
			`Note: "Family trip"`,
			"https://books.example.test/notice-books/time-off-requests",
		} {
			if !strings.Contains(message, part) {
				t.Fatalf("message missing %q:\n%s", part, message)
			}
		}
	case <-time.After(10 * time.Second):
		t.Fatal("SMTP relay did not receive the submitted notice")
	}
}

func TestTimeOffNoticesUseLaravelSubjectsAndText(t *testing.T) {
	f := newTimeOffMailFixture(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	host, port, _ := net.SplitHostPort(listener.Addr().String())
	portN, _ := strconv.Atoi(port)
	f.app.Settings().SMTP.Enabled = true
	f.app.Settings().SMTP.Host = host
	f.app.Settings().SMTP.Port = portN
	f.app.Settings().Meta.SenderAddress = "sender@example.test"
	f.app.Settings().Meta.AppURL = "https://books.example.test"
	messages := make(chan string, 4)
	go acceptTimeOffMail(listener, messages)

	awaitingID := enqueueTimeOffMail(t, f, ledger.TimeOffAwaitingOutboxKind,
		"awaiting:"+f.request.Id+":"+f.user.Id,
		ledger.TimeOffNoticePayload{RequestID: f.request.Id, UserID: f.user.Id})
	f.request.Set("status", "approved")
	f.request.Set("decided_by_user", f.user.Id)
	f.request.Set("decided_at", time.Now().UTC())
	f.request.Set("decision_note", "Enjoy")
	if err := f.app.Save(f.request); err != nil {
		t.Fatal(err)
	}
	decidedID := enqueueTimeOffMail(t, f, ledger.TimeOffDecidedOutboxKind,
		"decided:"+f.request.Id, ledger.TimeOffNoticePayload{RequestID: f.request.Id})
	staleID := enqueueTimeOffMail(t, f, ledger.TimeOffDecidedOutboxKind,
		"decided-stale:"+f.request.Id, ledger.TimeOffNoticePayload{RequestID: f.request.Id, Status: "denied"})
	runTimeOffMailWorker(t, f)
	waitTimeOffOutboxState(t, f.app, awaitingID, "delivered")
	waitTimeOffOutboxState(t, f.app, staleID, "cancelled")
	waitTimeOffOutboxState(t, f.app, decidedID, "delivered")

	got := []string{}
	for i := 0; i < 2; i++ {
		select {
		case message := <-messages:
			got = append(got, message)
		case <-time.After(10 * time.Second):
			t.Fatal("SMTP relay did not receive both notices")
		}
	}
	awaiting, decided := got[0], got[1]
	if strings.Contains(decided, "awaits payroll confirmation") {
		awaiting, decided = decided, awaiting
	}
	checks := []struct {
		message string
		parts   []string
	}{
		{awaiting, []string{
			"Subject: Time off for Employee Eve awaits payroll confirmation",
			"The absence was approved by Payroll Pat. Confirm the pay treatment to schedule it into payroll: 16 hours of Vacation, 2026-07-06 to 2026-07-07.",
			"https://books.example.test/notice-books/time-off-requests",
		}},
		{decided, []string{
			"Subject: Your time-off request was approved",
			"Your request for 16 hours of Vacation (2026-07-06 to 2026-07-07) was approved.",
			`Comment: "Enjoy"`,
			"https://books.example.test/my-pay/notice-books/time-off",
			`From: "Notice Brand" <no-reply@example.test>`,
		}},
	}
	for _, check := range checks {
		for _, part := range check.parts {
			if !strings.Contains(check.message, part) {
				t.Fatalf("message missing %q:\n%s", part, check.message)
			}
		}
	}
}

func acceptTimeOffMail(listener net.Listener, messages chan<- string) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go func(conn net.Conn) {
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
			fmt.Fprint(conn, "220 localhost\r\n")
			scanner := bufio.NewScanner(conn)
			for scanner.Scan() {
				line := scanner.Text()
				if line == "DATA" {
					fmt.Fprint(conn, "354 Send message\r\n")
					var message strings.Builder
					for scanner.Scan() && scanner.Text() != "." {
						message.WriteString(scanner.Text() + "\n")
					}
					messages <- message.String()
					fmt.Fprint(conn, "250 accepted\r\n")
					continue
				}
				fmt.Fprint(conn, "250 ok\r\n")
			}
		}(conn)
	}
}
