package maintenance

import (
	"bufio"
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/jobs"
)

func TestDurableOperatorSMTPRecordsAcceptance(t *testing.T) {
	app := maintenanceApp(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	portN, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	app.Settings().SMTP.Enabled = true
	app.Settings().SMTP.Host = host
	app.Settings().SMTP.Port = portN
	app.Settings().Meta.SenderAddress = "sender@example.test"
	messages := make(chan string, 1)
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
			line := scanner.Text()
			switch {
			case line == "DATA":
				fmt.Fprint(conn, "354 Send message\r\n")
				var message strings.Builder
				for scanner.Scan() && scanner.Text() != "." {
					message.WriteString(scanner.Text() + "\n")
				}
				messages <- message.String()
				fmt.Fprint(conn, "250 accepted\r\n")
			default:
				fmt.Fprint(conn, "250 ok\r\n")
			}
		}
	}()
	service := New(app, Settings{})
	if err := service.Bind(); err != nil {
		t.Fatal(err)
	}
	intent, err := jobs.Enqueue(app, jobs.Outbox, jobs.Intent{
		Kind: OperatorMailKind, DedupeKey: "smtp:one",
		Payload: Alert{Recipient: "operator@example.test", Subject: "Example alert", Text: "A job failed."},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.OnServe().Trigger(&core.ServeEvent{App: app}); err != nil {
		t.Fatal(err)
	}
	select {
	case message := <-messages:
		if !strings.Contains(message, "Subject: Example alert") || !strings.Contains(message, "A job failed.") {
			t.Fatalf("unexpected SMTP message %q", message)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("SMTP relay did not receive the message")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		row, err := app.FindRecordById(string(jobs.Outbox), intent.ID)
		if err != nil {
			t.Fatal(err)
		}
		if row.GetString("state") == "delivered" {
			if row.GetString("delivery_receipt") != "smtp-accepted" || row.GetInt("attempts") != 1 {
				t.Fatalf("receipt = %q, attempts = %d", row.GetString("delivery_receipt"), row.GetInt("attempts"))
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("delivery state = %q", row.GetString("state"))
		}
		time.Sleep(10 * time.Millisecond)
	}
}
