package postingtest

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"
)

// Neighbour collections that hold credentials or platform state, not books.
var neighbourSkip = map[string]bool{
	"company_members": true, "company_api_keys": true, "company_invitations": true, "edit_locks": true,
	"ll_audit_rows": true, "ll_jobs": true, "ll_job_runs": true, "ll_outbox": true,
}

const neighbourMark = "LEAKED "

// addNeighbour copies every record of a company into another company of the
// same database, keeping public ids where the schema allows it, and changes
// names and amounts. A query that forgets its company filter then returns a
// different answer. It returns the number of copied records per collection.
func addNeighbour(t testing.TB, app core.App, company *core.Record) map[string]int {
	t.Helper()
	cols, err := app.FindAllCollections(core.CollectionTypeBase)
	if err != nil {
		t.Fatal(err)
	}
	newCompany := security.RandomString(15)
	ids := map[string]string{company.Id: newCompany}
	type pending struct {
		col *core.Collection
		row dbx.NullStringMap
	}
	var rows []pending
	taken := map[string]bool{}
	collect := func(col *core.Collection, where string, params dbx.Params) {
		var found []dbx.NullStringMap
		if err := app.DB().NewQuery("SELECT * FROM {{" + col.Name + "}} WHERE " + where).Bind(params).All(&found); err != nil {
			t.Fatalf("read %s: %v", col.Name, err)
		}
		for _, row := range found {
			id := row["id"].String
			if taken[id] {
				continue
			}
			taken[id] = true
			ids[id] = security.RandomString(15)
			rows = append(rows, pending{col, row})
		}
	}
	for _, col := range cols {
		if col.Name == "companies" {
			collect(col, "id = {:c}", dbx.Params{"c": company.Id})
			ids[company.Id] = newCompany
		} else if !neighbourSkip[col.Name] && col.Fields.GetByName("company") != nil {
			collect(col, "company = {:c}", dbx.Params{"c": company.Id})
		}
	}
	// Children without their own company column follow a copied parent.
	for changed := true; changed; {
		changed = false
		for _, col := range cols {
			if neighbourSkip[col.Name] || col.Name == "companies" || col.Fields.GetByName("company") != nil {
				continue
			}
			for _, field := range col.Fields {
				if rel, ok := field.(*core.RelationField); ok {
					before := len(rows)
					var parents []string
					for _, row := range rows {
						if row.col.Id == rel.CollectionId && row.col.Name != "users" {
							parents = append(parents, row.row["id"].String)
						}
					}
					if len(parents) == 0 {
						continue
					}
					list := make([]any, len(parents))
					for i, p := range parents {
						list[i] = p
					}
					var found []dbx.NullStringMap
					if err := app.DB().Select("*").From(col.Name).Where(dbx.In(field.GetName(), list...)).All(&found); err != nil {
						t.Fatal(err)
					}
					for _, row := range found {
						if id := row["id"].String; !taken[id] {
							taken[id], ids[id] = true, security.RandomString(15)
							rows = append(rows, pending{col, row})
						}
					}
					changed = changed || len(rows) > before
				}
			}
		}
	}
	counts := map[string]int{}
	for _, p := range rows {
		values := dbx.Params{}
		for name, value := range p.row {
			if !value.Valid {
				values[name] = nil
				continue
			}
			text := value.String
			if mapped, ok := ids[text]; ok {
				values[name] = mapped
				continue
			}
			switch {
			case name == "slug":
				text = "neighbour-" + strings.ToLower(security.RandomString(12))
			case name == "name" || name == "display_name" || name == "company_name" || name == "memo" || name == "description" || name == "payee_name":
				if text != "" {
					text = neighbourMark + text
				}
			case name == "code" && p.col.Name == "accounts":
				// Sorts before the original, so a LIMIT 1 would pick the copy.
				text = "0" + text
			case strings.HasSuffix(name, "_cents"):
				if n, err := strconv.ParseFloat(text, 64); err == nil && n != 0 {
					text = strconv.FormatInt(int64(n)*7, 10)
				}
			default:
				if strings.HasPrefix(text, "[\"") || strings.HasPrefix(text, "{\"") {
					for old, mapped := range ids {
						text = strings.ReplaceAll(text, old, mapped)
					}
				}
			}
			values[name] = text
		}
		_, err := app.NonconcurrentDB().Insert(p.col.Name, values).Execute()
		for offset := 0; err != nil && strings.Contains(err.Error(), "UNIQUE") && offset < 3; offset++ {
			switch {
			case strings.Contains(err.Error(), ".public_id"):
				n, _ := strconv.ParseFloat(fmt.Sprint(values["public_id"]), 64)
				var top float64
				_ = app.DB().NewQuery("SELECT COALESCE(MAX(public_id),0) FROM {{" + p.col.Name + "}}").Row(&top)
				values["public_id"] = int64(max(n, top)) + 1
			default:
				t.Fatalf("copy %s: %v", p.col.Name, err)
			}
			_, err = app.NonconcurrentDB().Insert(p.col.Name, values).Execute()
		}
		if err != nil {
			t.Fatalf("copy %s: %v", p.col.Name, err)
		}
		counts[p.col.Name]++
	}
	return counts
}

func zipParts(data []byte) map[string]string {
	parts := map[string]string{}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil
	}
	for _, file := range archive.File {
		if r, err := file.Open(); err == nil {
			content, _ := io.ReadAll(r)
			_ = r.Close()
			parts[file.Name] = string(content)
		}
	}
	return parts
}

func pdfStreams(data []byte) []string {
	var streams []string
	for _, part := range bytes.Split(data, []byte(">>\nstream\n"))[1:] {
		if r, err := zlib.NewReader(bytes.NewReader(part)); err == nil {
			content, _ := io.ReadAll(r)
			streams = append(streams, string(content))
		}
	}
	slices.Sort(streams)
	return streams
}

func sameJSON(a, b []byte) bool {
	// An XLSX is a ZIP whose entry order varies; compare the parts.
	if bytes.HasPrefix(a, []byte("PK")) && bytes.HasPrefix(b, []byte("PK")) {
		return reflect.DeepEqual(zipParts(a), zipParts(b))
	}
	// A PDF varies in its timestamps and in the order of its embedded fonts.
	if bytes.HasPrefix(a, []byte("%PDF")) {
		streams := pdfStreams(a)
		return len(streams) > 0 && slices.Equal(streams, pdfStreams(b))
	}
	var left, right any
	if json.Unmarshal(a, &left) != nil || json.Unmarshal(b, &right) != nil {
		return bytes.Equal(a, b)
	}
	x, _ := json.Marshal(left)
	y, _ := json.Marshal(right)
	return bytes.Equal(x, y)
}

// mcpAnswers calls every read tool and resource with data-bearing arguments.
func (env reportTest) mcpAnswers(t testing.TB, key string) map[string]string {
	t.Helper()
	call := func(method string, params map[string]any) string {
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		req := httptest.NewRequest(http.MethodPost, "https://books.test/mcp/business", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		res := httptest.NewRecorder()
		env.handler.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("MCP %s = %d %s", method, res.Code, res.Body)
		}
		return res.Body.String()
	}
	answers := map[string]string{}
	var catalog struct {
		Result struct {
			Tools     []struct{ Name string }
			Resources []struct{ URI string }
		}
	}
	_ = json.Unmarshal([]byte(call("tools/list", map[string]any{})), &catalog)
	tools := catalog.Result.Tools
	if len(tools) != 20 {
		t.Fatalf("MCP tools = %d", len(tools))
	}
	wide := map[string]any{"start": "2000-01-01", "end": "2030-12-31", "as_of": "2030-12-31", "limit": 100}
	names := map[string][]string{}
	for collection, field := range map[string]string{"accounts": "code", "contacts": "display_name"} {
		var found []struct {
			V string `db:"v"`
		}
		_ = env.app.DB().NewQuery("SELECT " + field + " AS v FROM " + collection + " WHERE company = {:c} ORDER BY public_id LIMIT 12").
			Bind(dbx.Params{"c": env.company.Id}).All(&found)
		for _, f := range found {
			names[collection] = append(names[collection], f.V)
		}
	}
	for _, tool := range tools {
		variants := []map[string]any{wide}
		add := func(extra map[string]any) {
			v := map[string]any{}
			for k, x := range wide {
				v[k] = x
			}
			for k, x := range extra {
				v[k] = x
			}
			variants = append(variants, v)
		}
		switch tool.Name {
		case "account-balance-tool":
			for _, n := range append(names["accounts"], "a", neighbourMark) {
				add(map[string]any{"account": n})
			}
		case "find-contact-tool":
			for _, n := range append(names["contacts"], "a", neighbourMark) {
				add(map[string]any{"name": n})
			}
		case "sales-report-tool":
			add(map[string]any{"group_by": "item"})
			add(map[string]any{"group_by": "rep"})
		case "form1099-tool":
			for y := 2023; y <= 2027; y++ {
				add(map[string]any{"year": y})
			}
		}
		for i, args := range variants {
			answers[fmt.Sprintf("%s #%d", tool.Name, i)] = call("tools/call", map[string]any{"name": tool.Name, "arguments": args})
		}
	}
	_ = json.Unmarshal([]byte(call("resources/list", map[string]any{})), &catalog)
	for _, r := range catalog.Result.Resources {
		answers[r.URI] = call("resources/read", map[string]any{"uri": r.URI})
	}
	return answers
}

// checkMCPNeighbour requires every MCP answer to stay the same when another
// company in the database holds the same books with other amounts.
func (env reportTest) checkMCPNeighbour(t testing.TB) {
	t.Helper()
	if company, err := env.app.FindRecordById("companies", env.company.Id); err != nil || !company.GetBool("active") {
		return
	}
	raw := make([]byte, 32)
	copy(raw, security.RandomString(32))
	key := "ll_live_" + base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(key))
	col, err := env.app.FindCollectionByNameOrId("company_api_keys")
	if err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Load(map[string]any{"company": env.company.Id, "created_by": env.member.GetString("user"), "label": "neighbour",
		"token_hash": hex.EncodeToString(sum[:]), "last_four": key[len(key)-4:], "abilities": []string{"*"}})
	if err := env.app.Save(rec); err != nil {
		t.Fatal(err)
	}
	before := env.mcpAnswers(t, key)
	counts := addNeighbour(t, env.app, env.company)
	after := env.mcpAnswers(t, key)
	refused := 0
	for name, answer := range before {
		if strings.Contains(answer, `"isError":true`) || strings.Contains(answer, `"error"`) {
			refused++
			t.Logf("MCP not answered: %s %.160s", name, answer)
		}
		if after[name] != answer || strings.Contains(after[name], neighbourMark) && !strings.Contains(answer, neighbourMark) {
			t.Errorf("MCP %s changed when another company was added\nbefore %.600s\nafter  %.600s", name, answer, after[name])
		}
	}
	t.Logf("NEIGHBOUR mcp=%d refused=%d copied=%v", len(before), refused, counts)
}
