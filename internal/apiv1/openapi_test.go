package apiv1

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	apiassets "github.com/compdani/lineledger/api"
	"github.com/compdani/lineledger/internal/access"
	_ "github.com/compdani/lineledger/migrations"
	"gopkg.in/yaml.v3"
)

// wantOpenAPIOperations is the baseline v1 machine surface mounted by
// RegisterRoutes at this migration stage. These operations must stay in the
// served document; the router equivalence check also verifies every other
// authored operation is present exactly when its route is mounted.
var wantOpenAPIOperations = map[string][]string{
	"/assets":                              {"get", "post"},
	"/assets/{asset}":                      {"delete", "get", "patch"},
	"/deposits":                            {"get", "post"},
	"/deposits/{deposit}":                  {"delete", "get", "patch"},
	"/deposits/{deposit}/post":             {"post"},
	"/cheques":                             {"get", "post"},
	"/cheques/{cheque}":                    {"delete", "get", "patch"},
	"/cheques/{cheque}/post":               {"post"},
	"/items":                               {"get", "post"},
	"/items/{item}":                        {"delete", "get", "patch"},
	"/stock-adjustments":                   {"get", "post"},
	"/stock-adjustments/{stockAdjustment}": {"get", "patch", "delete"},
	"/stock-adjustments/{stockAdjustment}/post": {"post"},
	"/vendors":                          {"get", "post"},
	"/vendors/{contact}":                {"delete", "get", "patch"},
	"/employees":                        {"get", "post"},
	"/employees/{contact}":              {"delete", "get", "patch"},
	"/customers":                        {"get", "post"},
	"/customers/{contact}":              {"delete", "get", "patch"},
	"/accounts":                         {"get", "post"},
	"/accounts/{account}":               {"delete", "get", "patch"},
	"/asset-categories":                 {"get", "post"},
	"/asset-categories/{assetCategory}": {"delete", "get", "patch"},
	"/bank-reconciliations":             {"get", "post"},
	"/bank-reconciliations/{bankReconciliation}":          {"delete", "get", "patch"},
	"/bank-reconciliations/{bankReconciliation}/complete": {"post"},
	"/journal-entries":                             {"get", "post"},
	"/journal-entries/{journalEntry}":              {"delete", "get", "patch"},
	"/journal-entries/{journalEntry}/post":         {"post"},
	"/payment-methods":                             {"get", "post"},
	"/payment-methods/{paymentMethod}":             {"delete", "get", "patch"},
	"/payment-terms":                               {"get", "post"},
	"/payment-terms/{paymentTerm}":                 {"delete", "get", "patch"},
	"/tax-agencies":                                {"get", "post"},
	"/tax-agencies/{taxAgency}":                    {"delete", "get", "patch"},
	"/tax-codes":                                   {"get", "post"},
	"/tax-codes/{taxCode}":                         {"delete", "get", "patch"},
	"/tax-returns":                                 {"get", "post"},
	"/tax-returns/{taxReturn}":                     {"get", "patch", "delete"},
	"/tax-returns/{taxReturn}/file":                {"post"},
	"/tax-returns/{taxReturn}/void":                {"post"},
	"/tax-return-payments":                         {"get", "post"},
	"/tax-return-payments/{taxReturnPayment}":      {"get", "patch", "delete"},
	"/tax-return-payments/{taxReturnPayment}/post": {"post"},
	"/credit-memos":                                {"get", "post"},
	"/credit-memos/{creditMemo}":                   {"delete", "get", "patch"},
	"/credit-memos/{creditMemo}/post":              {"post"},
	"/receipts":                                    {"get", "post"},
	"/receipts/{receipt}":                          {"delete", "get", "patch"},
	"/receipts/{receipt}/post":                     {"post"},
	"/sales-orders":                                {"get", "post"},
	"/sales-orders/{salesOrder}":                   {"delete", "get", "patch"},
	"/sales-orders/{salesOrder}/fulfill":           {"post"},
	"/sales-orders/{salesOrder}/cancel":            {"post"},
	"/bills":                                       {"get", "post"},
	"/bills/{bill}":                                {"delete", "get", "patch"},
	"/bills/{bill}/post":                           {"post"},
	"/bill-payments":                               {"get", "post"},
	"/bill-payments/{billPayment}":                 {"delete", "get", "patch"},
	"/bill-payments/{billPayment}/post":            {"post"},
	"/transfers":                                   {"get", "post"},
	"/transfers/{transfer}":                        {"delete", "get", "patch"},
	"/transfers/{transfer}/post":                   {"post"},
}

func newOpenAPITestRouter(t *testing.T) *router.Router[*core.RequestEvent] {
	t.Helper()

	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ClearBootstrap() })
	if err := app.RunAppMigrations(); err != nil {
		t.Fatal(err)
	}

	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	RegisterRoutes(r, access.New())
	return r
}

func serveOpenAPI(t *testing.T, r *router.Router[*core.RequestEvent], req *http.Request) *httptest.ResponseRecorder {
	t.Helper()

	mux, err := r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, req)
	return res
}

func TestOpenAPIServesOnlyMountedV1Operations(t *testing.T) {
	r := newOpenAPITestRouter(t)

	req := httptest.NewRequest(http.MethodGet, OpenAPIPath, nil)
	// The endpoint is public: a malformed caller credential must not turn it
	// into an auth failure, and the host must never leak into the document.
	req.Host = "untrusted.example"
	req.Header.Set("Authorization", "Bearer not-a-real-key")
	req.Header.Set("X-Api-Key", "not-a-real-key")
	res := serveOpenAPI(t, r, req)

	if res.Code != http.StatusOK {
		t.Fatalf("GET %s returned %d, want 200: %s", OpenAPIPath, res.Code, res.Body.String())
	}
	if got := res.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	if strings.Contains(res.Body.String(), "untrusted.example") {
		t.Fatal("response contains the request-derived host")
	}
	if !strings.Contains(res.Body.String(), "#/components/") || strings.Contains(res.Body.String(), `\/`) {
		t.Fatal("response does not preserve the legacy unescaped-slash JSON shape")
	}

	var spec map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &spec); err != nil {
		t.Fatal(err)
	}

	if spec["openapi"] != "3.1.0" {
		t.Fatalf("openapi = %v, want 3.1.0", spec["openapi"])
	}
	info, _ := spec["info"].(map[string]any)
	if info["title"] != "LineLedger REST API" {
		t.Fatalf("info.title = %v, want LineLedger REST API", info["title"])
	}
	description, _ := info["description"].(string)
	if !strings.Contains(description, "require explicit") || !strings.Contains(description, "Retry-After") ||
		strings.Contains(description, "no scopes has full access") || strings.Contains(description, "X-RateLimit-") {
		t.Fatalf("info.description advertises an incorrect key or rate-limit contract: %s", description)
	}

	servers, _ := spec["servers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("servers = %#v, want one relative server", spec["servers"])
	}
	server, _ := servers[0].(map[string]any)
	if server["url"] != "/api/v1" {
		t.Fatalf("servers[0].url = %v, want /api/v1", server["url"])
	}

	paths, ok := spec["paths"].(map[string]any)
	if !ok {
		t.Fatal("document has no paths object")
	}
	documented := make(map[string][]string, len(paths))
	for path, rawItem := range paths {
		item, ok := rawItem.(map[string]any)
		if !ok {
			t.Fatalf("paths[%q] is not an object", path)
		}
		methods := make([]string, 0, len(openAPIOperationMethods))
		for _, method := range openAPIOperationMethods {
			if _, ok := item[method]; ok {
				methods = append(methods, method)
			}
		}
		sort.Strings(methods)
		documented[path] = methods
	}
	// The authored contract can gain resources before this migration stage
	// mounts them; require the current stage's operations to remain present
	// and let the router equivalence check below police every other path.
	for path, methods := range wantOpenAPIOperations {
		for _, method := range methods {
			if !hasOpenAPIMethod(documented[path], method) {
				t.Errorf("%s %s missing from served document", strings.ToUpper(method), path)
			}
		}
	}
	assertOpenAPIContractMatchesRouter(t, r, documented)

	components, ok := spec["components"].(map[string]any)
	if !ok {
		t.Fatal("document has no components object")
	}
	if _, ok := components["x-ops"]; ok {
		t.Fatal("components.x-ops was not removed after inlining")
	}

	for path, rawItem := range paths {
		item, _ := rawItem.(map[string]any)
		for _, method := range openAPIOperationMethods {
			operation, ok := item[method].(map[string]any)
			if !ok {
				continue
			}
			if _, ok := operation["$ref"]; ok {
				t.Errorf("%s %s still contains an operation $ref", strings.ToUpper(method), path)
			}
		}
	}

	// Sibling fields override the shared delete fragment; fragment responses
	// and headers survive the inline.
	deleteOp, _ := paths["/asset-categories/{assetCategory}"].(map[string]any)["delete"].(map[string]any)
	if deleteOp["summary"] != "Delete an asset category" {
		t.Fatalf("inlined delete summary = %v, want the sibling summary", deleteOp["summary"])
	}
	responses, _ := deleteOp["responses"].(map[string]any)
	if _, ok := responses["423"]; !ok {
		t.Fatal("inlined delete operation lost the shared 423 response")
	}

	assertOpenAPIRefsResolve(t, spec)
}

func hasOpenAPIMethod(methods []string, method string) bool {
	for _, candidate := range methods {
		if candidate == method {
			return true
		}
	}
	return false
}

// assertOpenAPIContractMatchesRouter proves the served document is exactly the
// intersection of the authored contract and the live router: an operation is
// advertised if and only if RegisterRoutes mounted it. This keeps a later
// resource registration from silently drifting out of (or into) the document.
func assertOpenAPIContractMatchesRouter(t *testing.T, r *router.Router[*core.RequestEvent], documented map[string][]string) {
	t.Helper()

	var source map[string]any
	if err := yaml.Unmarshal(apiassets.OpenAPIYAML, &source); err != nil {
		t.Fatal(err)
	}
	inlineOpenAPIXOps(source)

	paths, _ := source["paths"].(map[string]any)
	for path, rawItem := range paths {
		item, _ := rawItem.(map[string]any)
		for _, method := range openAPIOperationMethods {
			if _, ok := item[method]; !ok {
				continue
			}
			mounted := openAPIOperationMounted(r, method, path)
			advertised := hasOpenAPIMethod(documented[path], method)
			if mounted != advertised {
				t.Errorf("%s %s advertised=%t mounted=%t", strings.ToUpper(method), path, advertised, mounted)
			}
		}
	}
}

func TestOpenAPIPathMatchingNormalizesPathParameters(t *testing.T) {
	r := newOpenAPITestRouter(t)

	tests := []struct {
		method string
		path   string
		want   bool
	}{
		{"get", "/accounts/{account}", true},
		{"patch", "/accounts/{account}", true},
		{"post", "/accounts/{account}", false},
		{"post", "/journal-entries/{journalEntry}/post", true},
		{"get", "/journal-entries/{journalEntry}/post", false},
		{"get", "/bank-reconciliations/{bankReconciliation}", true},
		{"post", "/bank-reconciliations/{bankReconciliation}/complete", true},
		{"get", "/customers/{contact}", true},
	}
	for _, test := range tests {
		if got := openAPIOperationMounted(r, test.method, test.path); got != test.want {
			t.Errorf("openAPIOperationMounted(%q, %q) = %t, want %t", test.method, test.path, got, test.want)
		}
	}
}

func TestInlineOpenAPIXOpsPreservesLegacyMergeSemantics(t *testing.T) {
	const fixture = `
openapi: 3.1.0
info: {title: Fixture, version: "1"}
paths:
  /things/{thing}:
    parameters:
      - { $ref: '#/components/parameters/thing' }
    delete:
      $ref: '#/components/x-ops/remove'
      summary: Delete a thing
      tags: [Settings]
  /untouched:
    get:
      $ref: '#/components/schemas/NotAnOperation'
  /missing:
    get:
      $ref: '#/components/x-ops/absent'
      summary: Keep siblings
components:
  parameters:
    thing: { name: thing, in: path, required: true, schema: { type: string } }
  schemas:
    NotAnOperation: { type: object }
  x-ops:
    remove:
      summary: Delete the resource
      responses:
        '204': { description: Deleted. }
`

	var spec map[string]any
	if err := yaml.Unmarshal([]byte(fixture), &spec); err != nil {
		t.Fatal(err)
	}
	inlineOpenAPIXOps(spec)

	paths, _ := spec["paths"].(map[string]any)
	deleteOp, _ := paths["/things/{thing}"].(map[string]any)["delete"].(map[string]any)
	if deleteOp["summary"] != "Delete a thing" {
		t.Fatalf("summary = %v, want sibling override", deleteOp["summary"])
	}
	tags, _ := deleteOp["tags"].([]any)
	if !reflect.DeepEqual(tags, []any{"Settings"}) {
		t.Fatalf("tags = %#v, want sibling tags", deleteOp["tags"])
	}
	responses, _ := deleteOp["responses"].(map[string]any)
	if _, ok := responses["204"]; !ok {
		t.Fatal("fragment responses were not merged")
	}
	if _, ok := deleteOp["$ref"]; ok {
		t.Fatal("inlined operation still has $ref")
	}

	// A non-x-ops operation reference is left alone, matching the PHP
	// controller, which only resolves #/components/x-ops/.
	untouched, _ := paths["/untouched"].(map[string]any)["get"].(map[string]any)
	if untouched["$ref"] != "#/components/schemas/NotAnOperation" {
		t.Fatalf("untouched $ref = %v", untouched["$ref"])
	}

	// A missing fragment resolves to its siblings, as PHP's null-coalescing
	// merge did, instead of leaving an unresolvable operation ref.
	missing, _ := paths["/missing"].(map[string]any)["get"].(map[string]any)
	if missing["summary"] != "Keep siblings" {
		t.Fatalf("missing fragment summary = %v", missing["summary"])
	}
	if _, ok := missing["$ref"]; ok {
		t.Fatal("missing fragment left an unresolved $ref")
	}

	components, _ := spec["components"].(map[string]any)
	if _, ok := components["x-ops"]; ok {
		t.Fatal("components.x-ops was not removed")
	}
}

func assertOpenAPIRefsResolve(t *testing.T, spec map[string]any) {
	t.Helper()

	refs := make(map[string]struct{})
	var walk func(any)
	walk = func(node any) {
		switch value := node.(type) {
		case map[string]any:
			for key, child := range value {
				if key == "$ref" {
					if ref, ok := child.(string); ok {
						refs[ref] = struct{}{}
					}
					continue
				}
				walk(child)
			}
		case []any:
			for _, child := range value {
				walk(child)
			}
		}
	}
	walk(spec)

	for ref := range refs {
		if !strings.HasPrefix(ref, "#/") {
			t.Errorf("external $ref %q would depend on request or deployment context", ref)
			continue
		}
		var cursor any = spec
		for _, segment := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
			segment = strings.ReplaceAll(strings.ReplaceAll(segment, "~1", "/"), "~0", "~")
			object, ok := cursor.(map[string]any)
			if !ok {
				t.Errorf("unresolved $ref %q", ref)
				break
			}
			cursor, ok = object[segment]
			if !ok {
				t.Errorf("unresolved $ref %q", ref)
				break
			}
		}
	}
}

// TestOpenAPIResponseSchemasMatchGoldenResources proves the published document
// describes every real response field: each golden schema (taken from the
// Laravel Resources and asserted against live responses in golden_test.go) must
// appear in the matching components.schemas entry, and the document may only add
// fields that the port actually emits on a foreign-currency document.
func TestOpenAPIResponseSchemasMatchGoldenResources(t *testing.T) {
	r := newOpenAPITestRouter(t)
	spec, err := buildOpenAPIDocument(r)
	if err != nil {
		t.Fatal(err)
	}
	components, _ := spec["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)

	schemaNames := map[string]string{
		"accounts": "Account", "asset-categories": "AssetCategory", "assets": "Asset",
		"bank-reconciliations": "BankReconciliation", "bill-payments": "BillPayment", "bills": "Bill",
		"cheques": "Cheque", "customers": "Contact", "vendors": "Contact", "employees": "Contact",
		"credit-memos": "CreditMemo", "deposits": "Deposit", "invoices": "Invoice", "items": "Item",
		"journal-entries": "JournalEntry", "payment-methods": "PaymentMethod", "payment-terms": "PaymentTerm",
		"receipts": "Receipt", "sales-orders": "SalesOrder", "stock-adjustments": "StockAdjustment",
		"tax-agencies": "TaxAgency", "tax-codes": "TaxCode", "tax-return-payments": "TaxReturnPayment",
		"tax-returns": "TaxReturn", "transfers": "Transfer",
	}
	additive := map[string]map[string]bool{
		"Receipt":     {"currency_code": true, "fx_rate": true, "funding_currency_code": true, "funding_amount_cents": true, "funding_fx_rate": true, "home_amount_cents": true},
		"BillPayment": {"currency_code": true, "fx_rate": true, "funding_currency_code": true, "funding_amount_cents": true, "funding_fx_rate": true, "home_amount_cents": true},
	}
	for resource, schemaName := range schemaNames {
		resource, schemaName := resource, schemaName
		t.Run(resource, func(t *testing.T) {
			golden, ok := goldenResources[resource]
			if !ok {
				t.Fatalf("no golden schema for %s", resource)
			}
			rawSchema, ok := schemas[schemaName].(map[string]any)
			if !ok {
				t.Fatalf("components.schemas.%s is missing", schemaName)
			}
			properties, ok := rawSchema["properties"].(map[string]any)
			if !ok {
				t.Fatalf("%s has no properties object", schemaName)
			}
			for name := range golden.fields {
				if _, ok := properties[name]; !ok {
					t.Errorf("%s does not document response field %q", schemaName, name)
				}
			}
			for name := range properties {
				if _, ok := golden.fields[name]; ok {
					continue
				}
				if additive[schemaName][name] {
					continue
				}
				t.Errorf("%s documents %q, which no real company response contains", schemaName, name)
			}
		})
	}

	// The shared 423 example must be the real client-safe edit-lock sentence.
	responses, _ := components["responses"].(map[string]any)
	locked, _ := responses["Locked"].(map[string]any)
	content, _ := locked["content"].(map[string]any)
	media, _ := content["application/json"].(map[string]any)
	example, _ := media["example"].(map[string]any)
	message, _ := example["message"].(string)
	if !strings.HasSuffix(message, " is being edited by someone else in LineLedger. Try again shortly.") ||
		!strings.HasPrefix(message, "This ") {
		t.Fatalf("Locked response example = %q, want a real edit-lock message", message)
	}
}

// TestOpenAPIRequestFieldsMatchHandlers proves the published request schemas do
// not advertise a field the Go decoder ignores, and do not omit a field it reads.
// It reads the package's own struct tags with go/parser, so a handler change that
// is not reflected in the contract fails here.
func TestOpenAPIRequestFieldsMatchHandlers(t *testing.T) {
	r := newOpenAPITestRouter(t)
	spec, err := buildOpenAPIDocument(r)
	if err != nil {
		t.Fatal(err)
	}
	components, _ := spec["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)

	structs := goJSONStructTags(t)
	pairs := [][2]string{
		{"AccountInput", "accountInput"},
		{"ContactInput", "contactBody"},
		{"SalesOrderInput", "salesOrderWrite"},
		{"InvoiceInput", "invoiceWrite"},
		{"ReceiptInput", "receiptWrite"},
		{"CreditMemoInput", "creditMemoWrite"},
		{"BillInput", "billWrite"},
		{"BillPaymentInput", "billPaymentWrite"},
		{"ChequeInput", "chequeSavePayload"},
		{"DepositInput", "depositSavePayload"},
		{"TransferInput", "transferWrite"},
		{"BankReconciliationBeginInput", "bankReconciliationBeginPayload"},
		{"BankReconciliationUpdateInput", "bankReconciliationUpdatePayload"},
		{"JournalEntryInput", "journalSavePayload"},
		{"AssetInput", "assetBody"},
		{"AssetCategoryInput", "assetCategoryInput"},
		{"ItemInput", "itemBody"},
		{"PaymentTermInput", "paymentTermInput"},
		{"PaymentMethodInput", "paymentMethodInput"},
		{"TaxCodeInput", "taxCodeInput"},
		{"TaxAgencyInput", "taxAgencyInput"},
	}
	for _, pair := range pairs {
		pair := pair
		t.Run(pair[0], func(t *testing.T) {
			rawSchema, ok := schemas[pair[0]].(map[string]any)
			if !ok {
				t.Fatalf("components.schemas.%s is missing", pair[0])
			}
			properties, ok := rawSchema["properties"].(map[string]any)
			if !ok {
				t.Fatalf("%s has no properties", pair[0])
			}
			tags, ok := structs[pair[1]]
			if !ok {
				t.Fatalf("Go struct %s was not found", pair[1])
			}
			documented := make(map[string]bool, len(properties))
			for name := range properties {
				documented[name] = true
				if !tags[name] {
					t.Errorf("%s documents %q, but %s does not decode it", pair[0], name, pair[1])
				}
			}
			for name := range tags {
				if !documented[name] {
					t.Errorf("%s decodes %q, but %s does not document it", pair[1], name, pair[0])
				}
			}
		})
	}
}

func goJSONStructTags(t *testing.T) map[string]map[string]bool {
	t.Helper()
	entries, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]bool{}
	for _, name := range entries {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			typeSpec, ok := node.(*ast.TypeSpec)
			if !ok {
				return true
			}
			structure, ok := typeSpec.Type.(*ast.StructType)
			if !ok {
				return true
			}
			tags := map[string]bool{}
			for _, field := range structure.Fields.List {
				if field.Tag == nil {
					continue
				}
				raw, err := strconv.Unquote(field.Tag.Value)
				if err != nil {
					continue
				}
				jsonTag, ok := reflect.StructTag(raw).Lookup("json")
				if !ok {
					continue
				}
				tag := strings.Split(jsonTag, ",")[0]
				if tag == "" || tag == "-" {
					continue
				}
				tags[tag] = true
			}
			out[typeSpec.Name.Name] = tags
			return true
		})
	}
	return out
}
