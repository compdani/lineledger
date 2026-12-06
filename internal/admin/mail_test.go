package admin_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAdminMailSettingsSaveReloadTestAndSecrecy(t *testing.T) {
	env := newEnv(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	portN, _ := strconv.Atoi(port)
	messages := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
		fmt.Fprint(conn, "220 localhost\r\n")
		scanner := bufio.NewScanner(conn)
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case strings.EqualFold(line, "DATA"):
				fmt.Fprint(conn, "354 Send message\r\n")
				var message strings.Builder
				for scanner.Scan() && scanner.Text() != "." {
					message.WriteString(scanner.Text() + "\n")
				}
				messages <- message.String()
				fmt.Fprint(conn, "250 accepted\r\n")
			case strings.HasPrefix(strings.ToUpper(line), "AUTH"):
				fmt.Fprint(conn, "235 authenticated\r\n")
			default:
				fmt.Fprint(conn, "250 ok\r\n")
			}
		}
	}()

	body := fmt.Sprintf(`{"host":%q,"port":%d,"username":"token","password":"s3cret-pass","from_address":"books@example.com","from_name":"Acme Books"}`,
		host, portN)
	payload := env.expect(http.MethodPut, "/api/lineledger/admin/mail", body, env.adminTk, http.StatusOK)
	if strings.Contains(string(payload), "s3cret-pass") {
		t.Fatalf("mail response exposed the password: %s", payload)
	}
	var mail struct {
		Configured bool `json:"configured"`
		HasPass    bool `json:"has_password"`
	}
	if err := json.Unmarshal(payload, &mail); err != nil || !mail.Configured || !mail.HasPass {
		t.Fatalf("mail save response = %s", payload)
	}
	if env.app.Settings().SMTP.Password != "s3cret-pass" {
		t.Fatal("password was not saved")
	}

	// Blank keeps the saved password.
	body = fmt.Sprintf(`{"host":%q,"port":%d,"username":"token","password":"","from_address":"books@example.com","from_name":"Acme Books"}`, host, portN)
	env.expect(http.MethodPut, "/api/lineledger/admin/mail", body, env.adminTk, http.StatusOK)
	if env.app.Settings().SMTP.Password != "s3cret-pass" {
		t.Fatal("blank password overwrote the saved one")
	}

	// Test email round-trips through SMTP.
	env.expect(http.MethodPost, "/api/lineledger/admin/mail/test", "", env.adminTk, http.StatusOK)
	select {
	case message := <-messages:
		if !strings.Contains(message, "Juniper Tally test email") || !strings.Contains(message, env.admin.Email()) {
			t.Fatalf("test email = %q", message)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("SMTP relay did not receive the test email")
	}

	// Mail changes are audited without the password.
	if env.count("security_events", "event = 'mail_settings_updated'") != 2 {
		t.Fatal("mail settings changes were not audited")
	}
	var metadata string
	_ = env.app.DB().NewQuery("SELECT metadata FROM security_events WHERE event = 'mail_settings_updated' LIMIT 1").Row(&metadata)
	if strings.Contains(metadata, "s3cret-pass") || !strings.Contains(metadata, host) {
		t.Fatalf("mail audit metadata = %q", metadata)
	}

	// Forget removes the saved configuration.
	payload = env.expect(http.MethodDelete, "/api/lineledger/admin/mail", "", env.adminTk, http.StatusOK)
	if env.app.Settings().SMTP.Enabled || env.app.Settings().SMTP.Password != "" {
		t.Fatalf("forget left SMTP enabled=%v", env.app.Settings().SMTP.Enabled)
	}
	if strings.Contains(string(payload), "s3cret-pass") {
		t.Fatal("forget response exposed the password")
	}
}

func TestAdminMailRejectsAnInvalidConfiguration(t *testing.T) {
	env := newEnv(t)
	env.expect(http.MethodPut, "/api/lineledger/admin/mail",
		`{"host":"","port":70000,"from_address":"not-an-address","from_name":""}`, env.adminTk, http.StatusUnprocessableEntity)
	env.expect(http.MethodPut, "/api/lineledger/admin/mail",
		`{"host":"smtp.example.test","port":587.25,"from_address":"Sender <staff@example.test>","from_name":"Sender"}`,
		env.adminTk, http.StatusUnprocessableEntity)
	if env.app.Settings().SMTP.Enabled {
		t.Fatal("invalid mail settings were saved")
	}
	status, _ := env.do(http.MethodPost, "/api/lineledger/admin/mail/test", "", env.adminTk)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("test email without a server = %d", status)
	}
}
