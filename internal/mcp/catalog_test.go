package mcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func (f *testMCP) rpc(path, key, method string, params map[string]any) *httptestResponse {
	f.t.Helper()
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 10, "method": method, "params": params,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	w := f.request(http.MethodPost, path, key, string(payload), nil, http.StatusOK)
	var reply httptestResponse
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		f.t.Fatal(err)
	}
	return &reply
}

type httptestResponse struct {
	Result json.RawMessage
	Error  *rpcError
}

func TestReferenceResourcesMatchTools(t *testing.T) {
	f := newTestMCP(t)
	key := f.credential(1, []string{"*"}, time.Time{}, time.Time{})
	limited := f.credential(2, []string{"banking:read"}, time.Time{}, time.Time{})
	catalog := f.rpc(QAPath, key, "resources/list", nil)
	want := map[string]string{
		"lineledger://company/profile":       "company-profile-tool",
		"lineledger://accounts/chart":        "chart-of-accounts-tool",
		"lineledger://tax/codes":             "tax-codes-tool",
		"lineledger://items/catalog":         "items-catalog-tool",
		"lineledger://contacts/directory":    "contacts-directory-tool",
		"lineledger://lists/payment-methods": "payment-methods-tool",
	}
	var list struct{ Resources []resource }
	if err := json.Unmarshal(catalog.Result, &list); err != nil || len(list.Resources) != len(want) {
		t.Fatalf("unexpected resources: %+v", catalog)
	}
	for _, spec := range list.Resources {
		input := map[string]any{"uri": spec.URI}
		denied := f.rpc(QAPath, limited, "resources/read", input)
		if denied.Error == nil || denied.Error.Code != -32000 {
			t.Fatalf("resource authorization failed: %s %+v", spec.URI, denied)
		}
		reply := f.rpc(QAPath, key, "resources/read", input)
		var content struct {
			Contents []struct{ URI, MIMEType, Text string }
		}
		if err := json.Unmarshal(reply.Result, &content); err != nil || len(content.Contents) != 1 {
			t.Fatalf("unexpected resource result: %s %+v", spec.URI, reply)
		}
		tool, ok := want[spec.URI]
		if !ok || spec.MIMEType != "text/plain" || content.Contents[0].URI != spec.URI || content.Contents[0].MIMEType != "text/plain" {
			t.Fatalf("unexpected resource: %+v", spec)
		}
		expected := f.call(QAPath, key, tool, nil)
		if expected.IsError || content.Contents[0].Text != expected.Content[0].Text {
			t.Fatalf("resource and tool disagree: %+v %+v", content, expected)
		}
		delete(want, spec.URI)
	}
	removed := f.rpc(QAPath, key, "resources/read", map[string]any{"uri": "lineledger://reference/gifi"})
	if len(want) != 0 || removed.Error == nil || removed.Error.Code != -32002 {
		t.Fatalf("unexpected missing or retired resource: %v %+v", want, removed)
	}
}

func TestPromptCatalogAndValidation(t *testing.T) {
	f := newTestMCP(t)
	key := f.credential(1, []string{"*"}, time.Time{}, time.Time{})
	catalog := f.rpc(QAPath, key, "prompts/list", nil)
	var list struct{ Prompts []prompt }
	if err := json.Unmarshal(catalog.Result, &list); err != nil || len(list.Prompts) != 4 {
		t.Fatalf("unexpected prompts: %+v", catalog)
	}
	want := map[string]string{
		"month-end-close-review-prompt": "last_month", "ar-collections-prompt": "ytd",
		"sales-tax-filing-prep-prompt": "this_quarter", "year-end-tax-prep-checklist-prompt": "most recently completed fiscal year",
	}
	for _, spec := range list.Prompts {
		expected, ok := want[spec.Name]
		if !ok || len(spec.Arguments) != 1 || spec.Arguments[0].Required {
			t.Fatalf("unexpected prompt: %+v", spec)
		}
		reply := f.rpc(QAPath, key, "prompts/get", map[string]any{"name": spec.Name})
		var value struct {
			Messages []struct {
				Role    string
				Content textContent
			}
		}
		if err := json.Unmarshal(reply.Result, &value); err != nil || len(value.Messages) != 1 {
			t.Fatalf("unexpected prompt reply: %+v", reply)
		}
		message := value.Messages[0]
		if message.Role != "user" || message.Content.Type != "text" || !strings.Contains(message.Content.Text, "First Company") ||
			!strings.Contains(message.Content.Text, expected) || strings.Contains(message.Content.Text, "CRA") ||
			strings.Contains(message.Content.Text, "GIFI") {
			t.Fatalf("unexpected prompt message: %+v", message)
		}
		arg := spec.Arguments[0].Name
		overrideValue := "last_year"
		if arg == "fiscal_year" {
			overrideValue = "2025"
		}
		override := f.rpc(QAPath, key, "prompts/get", map[string]any{"name": spec.Name, "arguments": map[string]string{arg: overrideValue}})
		if override.Error != nil || !strings.Contains(string(override.Result), overrideValue) {
			t.Fatalf("argument not applied: %+v", override)
		}
		invalid := f.rpc(QAPath, key, "prompts/get", map[string]any{"name": spec.Name, "arguments": map[string]string{arg: strings.Repeat("X", 31)}})
		if invalid.Error == nil || invalid.Error.Code != -32602 {
			t.Fatalf("invalid prompt accepted: %+v", invalid)
		}
		delete(want, spec.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing prompts: %v", want)
	}
	for _, method := range []string{"resources/list", "prompts/list"} {
		reply := f.rpc(ActionsPath, key, method, nil)
		if reply.Error == nil || reply.Error.Code != -32601 {
			t.Fatalf("unexpected action server response to %s: %+v", method, reply)
		}
	}
}
