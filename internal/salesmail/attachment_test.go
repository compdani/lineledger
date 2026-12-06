package salesmail_test

import (
	"bytes"
	"compress/zlib"
	"io"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/salesmail"
	"net/mail"
)

// The emailed invoice is the printed invoice, with its tax and subtotal.
func TestInvoiceAttachmentShowsSubtotalAndTax(t *testing.T) {
	env := newMailTestEnv(t)
	env.invoice.Load(map[string]any{"tax_cents": 825, "total_cents": 10825})
	if err := env.app.Save(env.invoice); err != nil {
		t.Fatal(err)
	}
	pdf, name, err := salesmail.InvoicePDF(env.app, env.company, env.invoice)
	if err != nil {
		t.Fatal(err)
	}
	// Text is drawn as UTF-16BE in compressed page streams.
	var page bytes.Buffer
	for _, part := range bytes.Split(pdf, []byte(">>\nstream\n"))[1:] {
		if r, err := zlib.NewReader(bytes.NewReader(part)); err == nil {
			_, _ = io.Copy(&page, r)
		}
	}
	text := strings.ReplaceAll(page.String(), "\x00", "")
	for _, want := range []string{"Subtotal", "100.00", "Tax", "8.25", "108.25", "Thank you!"} {
		if !strings.Contains(text, want) {
			t.Errorf("attachment %s misses %q", name, want)
		}
	}
}

// An automated send has no staff member: the portal enrollment names nobody,
// and another contact with the same email does not stop the invoice.
func TestAutomatedSendEnrollsWithoutNamingAPerson(t *testing.T) {
	env := newMailTestEnv(t)
	other := save(t, env.app, "contacts", map[string]any{
		"public_id": 12, "company": env.company.Id, "display_name": "Twin", "email": "buyer@harbour.test",
		"is_customer": true, "is_active": true,
	})
	env.contact.Set("invoice_emails_enabled", true)
	if err := env.app.Save(env.contact); err != nil {
		t.Fatal(err)
	}
	sends := 0
	send := func() {
		t.Helper()
		ok, err := salesmail.SendInvoice(env.app, env.company, env.invoice, env.contact, salesmail.InvoiceSendInput{
			To: []mail.Address{{Address: "buyer@harbour.test"}}, Enroll: true,
		}, func(core.App, *core.Record, salesmail.Email) (bool, error) { sends++; return true, nil })
		if err != nil || !ok {
			t.Fatalf("send = %v, %v", ok, err)
		}
	}
	send()
	links, err := env.app.FindAllRecords(auth.CollectionPortalContactLinks)
	if err != nil || len(links) != 1 || links[0].GetString("enrolled_by") != "" {
		t.Fatalf("links = %v, %v", links, err)
	}
	events, err := env.app.FindRecordsByFilter(auth.CollectionSecurityEvents, "event = {:event}", "", 0, 0, map[string]any{"event": auth.EventPortalLinkEnrolled})
	if err != nil || len(events) != 1 || events[0].GetString("actor_collection") != "" || events[0].GetString("user") != "" {
		t.Fatalf("enrollment events = %v, %v", events, err)
	}
	// Give the address to the other contact first, then send again.
	if err := env.app.Delete(links[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.EnrollPortalContact(env.app, auth.EnrollPortalContactInput{
		Audience: auth.AudienceCustomer, CompanyID: env.company.Id, ContactRef: salesmail.ContactRef(other), Email: "buyer@harbour.test",
	}); err != nil {
		t.Fatal(err)
	}
	send()
	if sends != 2 {
		t.Fatalf("sends = %d", sends)
	}
}
