package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/ledger"
)

func TestParseJournalCommandPreservesExactCents(t *testing.T) {
	const body = `{"revision":4,"date":"2026-11-26","lines":[{"account_id":7,"debit_cents":9007199254740993,"credit_cents":0}]}`
	e := journalRequest("42", body, "a-request-key")
	command, err := parseJournalCommand(e, ledger.ActionUpdate)
	if err != nil {
		t.Fatal(err)
	}
	if command.EntryID != 42 || command.Revision != 4 || command.IdempotencyKey != "a-request-key" {
		t.Fatalf("incorrect envelope: %+v", command)
	}
	if len(command.Lines) != 1 || command.Lines[0].DebitCents != 9_007_199_254_740_993 {
		t.Fatalf("decoded cents changed before validation: %+v", command.Lines)
	}
}

func TestParseJournalCommandRejectsInvalidEnvelopes(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   string
		body string
		keys []string
		want int
	}{
		{"missing idempotency key", "1", `{"revision":1}`, nil, http.StatusBadRequest},
		{"duplicate idempotency header", "1", `{"revision":1}`, []string{"one", "two"}, http.StatusBadRequest},
		{"missing revision", "1", `{}`, []string{"one"}, http.StatusBadRequest},
		{"unknown field", "1", `{"revision":1,"company":"other"}`, []string{"one"}, http.StatusBadRequest},
		{"extra JSON", "1", `{"revision":1} {}`, []string{"one"}, http.StatusBadRequest},
		{"fractional cents", "1", `{"revision":1,"lines":[{"debit_cents":1.5}]}`, []string{"one"}, http.StatusBadRequest},
		{"unreachable public id", "9007199254740992", `{"revision":1}`, []string{"one"}, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseJournalCommand(journalRequest(tc.id, tc.body, tc.keys...), ledger.ActionPost)
			var apiErr *router.ApiError
			if !errors.As(err, &apiErr) || apiErr.Status != tc.want {
				t.Fatalf("error = %#v, want HTTP %d", err, tc.want)
			}
		})
	}
}

func journalRequest(id, body string, keys ...string) *core.RequestEvent {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.SetPathValue("id", id)
	for _, key := range keys {
		req.Header.Add("Idempotency-Key", key)
	}
	return &core.RequestEvent{Event: router.Event{Request: req, Response: httptest.NewRecorder()}}
}
