package maintenance

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/jobs"
)

func TestScheduledReportEmailDedupeAttachmentsAndRevocation(t *testing.T) {
	app := maintenanceApp(t)
	service := New(app, Settings{})
	insert := func(table string, values map[string]any) *core.Record {
		t.Helper()
		col, err := app.FindCollectionByNameOrId(table)
		if err != nil {
			t.Fatal(err)
		}
		record := core.NewRecord(col)
		for key, value := range values {
			record.Set(key, value)
		}
		if err := app.Save(record); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		return record
	}
	company := insert("companies", map[string]any{
		"name": "Scheduled Books", "slug": "scheduled-books", "timezone": "America/Chicago",
		"currency_code": "USD", "address_country": "US", "active": true, "setup_completed_at": time.Now(), "fiscal_year_start_month": 1,
	})
	at := time.Date(2026, 3, 1, 3, 0, 0, 0, time.UTC)
	twoSchedules := make([]*core.Record, 0, 2)
	var revoked *core.Record
	for i, name := range []string{"reports", "revoked"} {
		email := name + "@example.test"
		user := insert("users", map[string]any{"email": email, "password": "ReportTest!99999", "active": true, "verified": true, "name": name})
		member := insert("company_members", map[string]any{"user": user.Id, "company": company.Id, "role": "owner", "active": true})
		if i == 1 {
			revoked = member
		}
		for _, doc := range access.New().Options().RequiredLegalDocs {
			insert("legal_acceptances", map[string]any{"user": user.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": at})
		}
		group := insert("memorized_report_groups", map[string]any{"company": company.Id, "user": user.Id, "name": "Month end"})
		for _, key := range []string{"reports.income-statement", "reports.customer-contact-list", "reports.general-ledger"} {
			insert("memorized_reports", map[string]any{
				"company": company.Id, "user": user.Id, "name": key, "group": group.Id, "report_key": key,
				"settings": url.Values{"range": {"this_month"}, "start": {"2024-04-01"}, "end": {"2024-04-30"}},
			})
		}
		schedule := insert(ReportEmailScheduleCollection, map[string]any{
			"company": company.Id, "user": user.Id, "group": group.Id, "frequency": "monthly", "day_anchor": "last_day",
			"end_type": "never", "start_date": "2025-01-31", "next_run_date": "2025-01-31", "revision": 1,
			"recipients": []string{name + "-recipient@example.test"}, "attach_xlsx": true, "is_active": true,
		})
		twoSchedules = append(twoSchedules, schedule)
		for range 2 {
			if err := app.RunInTransaction(func(tx core.App) error { return service.queueReportEmails(tx, company.Id, schedule.Id, at) }); err != nil {
				t.Fatal(err)
			}
		}
		saved, err := app.FindRecordById(ReportEmailScheduleCollection, schedule.Id)
		if err != nil || saved.GetString("next_run_date") != "2026-03-31" || saved.GetInt("occurrences_generated") != 1 {
			t.Fatalf("company date or catch-up differs: %v, %v", saved, err)
		}
	}
	intents, err := app.FindRecordsByFilter(string(jobs.Outbox), "kind = {:kind}", "id", 0, 0, dbx.Params{"kind": ReportEmailKind})
	if err != nil || len(intents) != 4 {
		t.Fatalf("expected one intent per eligible report and occurrence, got %d: %v", len(intents), err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	app.Settings().SMTP.Enabled = true
	app.Settings().SMTP.Host = host
	app.Settings().SMTP.Port, _ = strconv.Atoi(port)
	app.Settings().Meta.SenderAddress = "sender@example.test"
	messages := make(chan string, 4)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				fmt.Fprint(conn, "220 localhost\r\n")
				scanner := bufio.NewScanner(conn)
				for scanner.Scan() {
					line := scanner.Text()
					if strings.HasPrefix(line, "RCPT TO:<revoked-recipient@example.test>") {
						revoked.Set("active", false)
						if err := app.Save(revoked); err != nil {
							t.Error(err)
						}
					}
					if line != "DATA" {
						fmt.Fprint(conn, "250 ok\r\n")
						continue
					}
					fmt.Fprint(conn, "354 Send message\r\n")
					var body strings.Builder
					for scanner.Scan() {
						if scanner.Text() == "." {
							fmt.Fprint(conn, "250 accepted\r\n")
							messages <- body.String()
							break
						}
						body.WriteString(scanner.Text() + "\r\n")
					}
				}
			}()
		}
	}()
	if err := jobs.Bind(app, 1, jobs.Handler{Queue: jobs.Outbox, Kind: ReportEmailKind, Run: service.sendScheduledReport}); err != nil {
		t.Fatal(err)
	}
	if err := app.OnServe().Trigger(&core.ServeEvent{App: app}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	for range 2 {
		select {
		case content := <-messages:
			assertScheduledReportAttachments(t, content)
		case <-ctx.Done():
			t.Fatal("scheduled report emails never reached SMTP")
		}
	}
	for {
		rows, err := app.FindRecordsByFilter(string(jobs.Outbox), "kind = {:kind}", "id", 0, 0, dbx.Params{"kind": ReportEmailKind})
		if err != nil {
			t.Fatal(err)
		}
		var delivered, cancelled int
		for _, row := range rows {
			switch row.GetString("state") {
			case "delivered":
				if row.GetString("delivery_receipt") != "smtp-accepted" {
					t.Fatal("delivery has no SMTP acceptance receipt")
				}
				delivered++
			case "cancelled":
				cancelled++
			}
		}
		if delivered == 2 && cancelled == 2 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("history: delivered=%d cancelled=%d", delivered, cancelled)
		case <-time.After(20 * time.Millisecond):
		}
	}
	saved, err := app.FindRecordById(ReportEmailScheduleCollection, twoSchedules[1].Id)
	if err != nil || saved.GetBool("is_active") || saved.GetString("paused_reason") == "" {
		t.Fatalf("revoked schedule wasn't paused: %v, %v", saved, err)
	}
	select {
	case <-messages:
		t.Fatal("revoked schedule sent mail")
	default:
	}
}

func assertScheduledReportAttachments(t *testing.T, content string) {
	t.Helper()
	assertScheduledReportAttachmentsFrom(t, content, "reports@example.test")
}

func assertScheduledReportAttachmentsFrom(t *testing.T, content, replyTo string) {
	t.Helper()
	message, err := mail.ReadMessage(strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(message.Header.Get("Reply-To"), replyTo) {
		t.Fatalf("unexpected reply-to %q", message.Header.Get("Reply-To"))
	}
	kind, params, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/mixed" {
		t.Fatalf("mail is not multipart: %v", err)
	}
	reader := multipart.NewReader(message.Body, params["boundary"])
	if _, err := reader.NextPart(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{".csv", ".xlsx"} {
		part, err := reader.NextPart()
		if err != nil || !strings.HasSuffix(part.FileName(), suffix) {
			t.Fatalf("missing %s attachment: %v", suffix, err)
		}
		data, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, part))
		if err != nil || len(data) == 0 || suffix == ".xlsx" && !strings.HasPrefix(string(data), "PK") {
			t.Fatalf("invalid %s attachment: %v", suffix, err)
		}
	}
}

func TestScheduledReportEmailSyncSendsInlineAndAdvancesOnce(t *testing.T) {
	app := maintenanceApp(t)
	service := New(app, Settings{})
	insert := func(table string, values map[string]any) *core.Record {
		t.Helper()
		col, err := app.FindCollectionByNameOrId(table)
		if err != nil {
			t.Fatal(err)
		}
		record := core.NewRecord(col)
		for key, value := range values {
			record.Set(key, value)
		}
		if err := app.Save(record); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		return record
	}
	company := insert("companies", map[string]any{
		"name": "Sync Books", "slug": "sync-books", "timezone": "UTC", "currency_code": "USD",
		"address_country": "US", "active": true, "setup_completed_at": time.Now(), "fiscal_year_start_month": 1,
	})
	user := insert("users", map[string]any{
		"email": "sync@example.test", "password": "ReportTest!99999", "active": true, "verified": true, "name": "Sync Owner",
	})
	insert("company_members", map[string]any{"user": user.Id, "company": company.Id, "role": "owner", "active": true})
	for _, doc := range access.New().Options().RequiredLegalDocs {
		insert("legal_acceptances", map[string]any{"user": user.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now()})
	}
	group := insert("memorized_report_groups", map[string]any{"company": company.Id, "user": user.Id, "name": "Sync group"})
	report := insert("memorized_reports", map[string]any{
		"company": company.Id, "user": user.Id, "name": "Monthly income", "group": group.Id,
		"report_key": "reports.income-statement", "settings": url.Values{"range": {"this_month"}},
	})
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	schedule := insert(ReportEmailScheduleCollection, map[string]any{
		"company": company.Id, "user": user.Id, "report": report.Id, "frequency": "monthly", "day_anchor": "day_of_month",
		"end_type": "never", "start_date": yesterday, "next_run_date": yesterday, "revision": 1, "day_of_month": 28,
		"recipients": []string{"owner-recipient@example.test"}, "attach_xlsx": true, "is_active": true,
	})

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	app.Settings().SMTP.Enabled = true
	app.Settings().SMTP.Host = host
	app.Settings().SMTP.Port, _ = strconv.Atoi(port)
	app.Settings().Meta.SenderAddress = "sender@example.test"
	messages := make(chan string, 4)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprint(conn, "220 localhost\r\n")
		scanner := bufio.NewScanner(conn)
		for scanner.Scan() {
			if scanner.Text() != "DATA" {
				fmt.Fprint(conn, "250 ok\r\n")
				continue
			}
			fmt.Fprint(conn, "354 Send message\r\n")
			var body strings.Builder
			for scanner.Scan() {
				if scanner.Text() == "." {
					fmt.Fprint(conn, "250 accepted\r\n")
					messages <- body.String()
					return
				}
				body.WriteString(scanner.Text() + "\r\n")
			}
		}
	}()
	sent, err := service.SendDueReportEmailsNow(context.Background(), company.Id)
	if err != nil || sent != 1 {
		t.Fatalf("sync send = %d, %v", sent, err)
	}
	select {
	case content := <-messages:
		assertScheduledReportAttachmentsFrom(t, content, "sync@example.test")
	case <-time.After(5 * time.Second):
		t.Fatal("sync report email never reached SMTP")
	}
	saved, err := app.FindRecordById(ReportEmailScheduleCollection, schedule.Id)
	if err != nil || saved.GetInt("occurrences_generated") != 1 || saved.GetString("next_run_date") <= yesterday {
		t.Fatalf("schedule did not advance exactly once: %v, %v", saved, err)
	}
	if sent, err := service.SendDueReportEmailsNow(context.Background(), company.Id); err != nil || sent != 0 {
		t.Fatalf("second sync sent again: %d, %v", sent, err)
	}
}

// The command and the server working on the same schedule queue one email, and
// an email the command could not send stays queued for the server.
func TestScheduledReportEmailSyncSharesTheQueue(t *testing.T) {
	app := maintenanceApp(t)
	service := New(app, Settings{})
	insert := func(table string, values map[string]any) *core.Record {
		t.Helper()
		col, err := app.FindCollectionByNameOrId(table)
		if err != nil {
			t.Fatal(err)
		}
		record := core.NewRecord(col)
		for key, value := range values {
			record.Set(key, value)
		}
		if err := app.Save(record); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		return record
	}
	company := insert("companies", map[string]any{"name": "Race Books", "slug": "race-books", "timezone": "UTC", "currency_code": "USD",
		"address_country": "US", "active": true, "setup_completed_at": time.Now(), "fiscal_year_start_month": 1})
	user := insert("users", map[string]any{"email": "race@example.test", "password": "ReportTest!99999", "active": true, "verified": true, "name": "Owner"})
	insert("company_members", map[string]any{"user": user.Id, "company": company.Id, "role": "owner", "active": true})
	for _, doc := range access.New().Options().RequiredLegalDocs {
		insert("legal_acceptances", map[string]any{"user": user.Id, "document_key": doc.Key, "version": doc.Version, "accepted_at": time.Now()})
	}
	report := insert("memorized_reports", map[string]any{"company": company.Id, "user": user.Id, "name": "Income",
		"report_key": "reports.income-statement", "settings": url.Values{"range": {"this_month"}}})
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	schedule := insert(ReportEmailScheduleCollection, map[string]any{"company": company.Id, "user": user.Id, "report": report.Id,
		"frequency": "monthly", "day_anchor": "day_of_month", "end_type": "never", "start_date": yesterday, "next_run_date": yesterday,
		"revision": 1, "day_of_month": 28, "recipients": []string{"to@example.test"}, "is_active": true})

	// SMTP is off, so nothing can be sent.
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if sent, _ := service.SendDueReportEmailsNow(context.Background(), company.Id); sent != 0 {
				t.Errorf("%d emails reported as sent without a mail server", sent)
			}
		})
	}
	wg.Wait()
	rows, err := app.FindRecordsByFilter(string(jobs.Outbox), "kind = {:kind}", "", 0, 0, dbx.Params{"kind": ReportEmailKind})
	if err != nil || len(rows) != 1 {
		t.Fatalf("%d queued emails, %v", len(rows), err)
	}
	if state := rows[0].GetString("status") + rows[0].GetString("delivery_state"); strings.Contains(state, "delivered") {
		t.Fatalf("an unsent email is %s", state)
	}
	saved, err := app.FindRecordById(ReportEmailScheduleCollection, schedule.Id)
	if err != nil || saved.GetInt("occurrences_generated") != 1 {
		t.Fatalf("occurrences = %d, %v", saved.GetInt("occurrences_generated"), err)
	}
}

func TestScheduledReportEmailDispatchesAtSevenUTC(t *testing.T) {
	app := maintenanceApp(t)
	at := time.Date(2026, 6, 22, 7, 0, 0, 0, time.UTC)
	for _, now := range []time.Time{at.Add(-time.Minute), at, at.Add(time.Minute)} {
		if err := reportEmailSchedule.EnqueueDue(app, now); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := app.FindRecordsByFilter(string(jobs.Job), "kind = {:kind}", "available_at", 0, 0, dbx.Params{"kind": ReportEmailsKind})
	if err != nil || len(runs) != 2 {
		t.Fatalf("expected yesterday and today's single window: %d, %v", len(runs), err)
	}
	for i, start := range []time.Time{at.AddDate(0, 0, -1), at} {
		if !runs[i].GetDateTime("available_at").Time().Equal(start) {
			t.Fatalf("expected %s, got %s", start, runs[i].GetString("available_at"))
		}
	}
}
