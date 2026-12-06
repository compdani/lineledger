package apiv1

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	apiassets "github.com/compdani/lineledger/api"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"gopkg.in/yaml.v3"
)

// v1AbilityScopes is the complete Laravel ability vocabulary: every
// ApiAbility domain plus every ApiResource child scope, read and write.
func v1AbilityScopes() []string {
	domains := []string{"sales", "purchases", "banking", "accounting", "inventory", "tax", "settings"}
	resources := []string{
		"customers", "sales-orders", "invoices", "receipts", "credit-memos",
		"vendors", "employees", "bills", "bill-payments",
		"cheques", "deposits", "transfers", "bank-reconciliations",
		"accounts", "journal-entries", "assets", "asset-categories",
		"items", "stock-adjustments",
		"tax-codes", "tax-agencies", "tax-returns", "tax-return-payments",
		"payment-terms", "payment-methods",
	}
	scopes := make([]string, 0, 2*(len(domains)+len(resources)))
	for _, name := range append(domains, resources...) {
		scopes = append(scopes, name+":read", name+":write")
	}
	sort.Strings(scopes)
	return scopes
}

// v1ResourceDomains mirrors app/Enums/ApiResource.php::domain().
func v1ResourceDomains() map[string]string {
	return map[string]string{
		"customers": "sales", "sales-orders": "sales", "invoices": "sales", "receipts": "sales", "credit-memos": "sales",
		"vendors": "purchases", "employees": "purchases", "bills": "purchases", "bill-payments": "purchases",
		"cheques": "banking", "deposits": "banking", "transfers": "banking", "bank-reconciliations": "banking",
		"accounts": "accounting", "journal-entries": "accounting", "assets": "accounting", "asset-categories": "accounting",
		"items": "inventory", "stock-adjustments": "inventory",
		"tax-codes": "tax", "tax-agencies": "tax", "tax-returns": "tax", "tax-return-payments": "tax",
		"payment-terms": "settings", "payment-methods": "settings",
	}
}

// grantSatisfies re-implements Laravel CompanyApiKey::hasAbility so the test
// states the contract independently of the production Principal.HasScope code.
func grantSatisfies(granted, required string) bool {
	if granted == required {
		return true
	}
	name, action, _ := strings.Cut(required, ":")
	if action == "read" && granted == name+":write" {
		return true
	}
	domain := v1ResourceDomains()[name]
	if domain == "" {
		return false
	}
	if granted == domain+":"+action {
		return true
	}
	return action == "read" && granted == domain+":write"
}

type v1Operation struct {
	method   string
	path     string // OpenAPI template, e.g. /customers/{contact}
	ability  string
	section  auth.Section // empty when no route-level section kill switch applies
	resource string
}

// v1DocumentedOperations reads the authored contract and derives the ability
// each operation requires from its resource segment, exactly as routes/api.php
// does with its shared $resource helper. PUT is mounted as a PATCH alias by the
// Go router and is not documented separately.
func v1DocumentedOperations(t *testing.T) []v1Operation {
	t.Helper()
	var source map[string]any
	if err := yaml.Unmarshal(apiassets.OpenAPIYAML, &source); err != nil {
		t.Fatal(err)
	}
	paths, _ := source["paths"].(map[string]any)
	sectioned := map[string]auth.Section{
		"customers": auth.SectionCustomers, "vendors": auth.SectionVendors, "employees": auth.SectionEmployees,
		"cheques": auth.SectionBanking, "deposits": auth.SectionBanking, "bank-reconciliations": auth.SectionBanking,
		"items": auth.SectionInventory, "stock-adjustments": auth.SectionInventory,
	}
	ops := make([]v1Operation, 0, 160)
	for path, raw := range paths {
		item, _ := raw.(map[string]any)
		resource := strings.Split(strings.TrimPrefix(path, "/"), "/")[0]
		for _, method := range openAPIOperationMethods {
			if _, ok := item[method].(map[string]any); !ok {
				continue
			}
			action := "write"
			if method == "get" || method == "head" {
				action = "read"
			}
			ops = append(ops, v1Operation{method: method, path: path, ability: resource + ":" + action, resource: resource, section: sectioned[resource]})
			if method == "patch" {
				ops = append(ops, v1Operation{method: "put", path: path, ability: resource + ":write", resource: resource, section: sectioned[resource]})
			}
		}
	}
	sort.Slice(ops, func(i, j int) bool {
		if ops[i].path != ops[j].path {
			return ops[i].path < ops[j].path
		}
		return ops[i].method < ops[j].method
	})
	return ops
}

// concreteV1Path turns a documented template into a request path. Every record
// binding is replaced with an id that does not exist in the fixture company, so
// an authorized request reaches the handler and answers 404 without writing.
func concreteV1Path(path string) string {
	parts := strings.Split(path, "/")
	for i, part := range parts {
		if strings.HasPrefix(part, "{") {
			parts[i] = "999999"
		}
	}
	return "/api/v1" + strings.Join(parts, "/")
}

func newV1Mux(t *testing.T, a *apiTest) http.Handler {
	t.Helper()
	r, err := apis.NewRouter(a.app)
	if err != nil {
		t.Fatal(err)
	}
	RegisterRoutes(r, access.New())
	mux, err := r.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	return mux
}

// directKey mints a company_api_key row without going through the step-up
// management route, so the ability matrix test can hold every scope at once.
func (a *apiTest) directKey(abilities []string) string {
	a.t.Helper()
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		a.t.Fatal(err)
	}
	raw := keyPrefix + base64.RawURLEncoding.EncodeToString(random[:])
	a.save(CollectionAPIKeys, map[string]any{
		"company": a.company.Id, "created_by": a.owner.Id, "label": "matrix",
		"token_hash": digest(raw), "last_four": raw[len(raw)-4:], "abilities": abilities,
	})
	return raw
}

func callV1(mux http.Handler, method, path, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, req)
	return res
}

func abilityDenial(scope string) string {
	return fmt.Sprintf("This API key is not permitted to perform the %q action.", scope)
}

// TestEveryV1OperationRequiresItsAbility enumerates every operation the
// authored contract advertises (plus the PUT alias the router mounts) and
// proves three things for each: the operation is mounted, a key holding the
// required ability is not refused by the ability gate, and a key holding any
// other single ability is refused with Laravel's exact 403 message.
func TestEveryV1OperationRequiresItsAbility(t *testing.T) {
	a := newAPITest(t)
	operations := v1DocumentedOperations(t)

	if len(operations) < 90 {
		t.Fatalf("derived only %d operations; the contract or test lost routes", len(operations))
	}

	// Every operation must be mounted after normalizing the OpenAPI parameter
	// names to the router's {id} bindings.
	r, err := apis.NewRouter(a.app)
	if err != nil {
		t.Fatal(err)
	}
	RegisterRoutes(r, access.New())
	for _, op := range operations {
		routerPath := openAPIPathParameter.ReplaceAllString(op.path, "{id}")
		if !r.HasRoute(strings.ToUpper(op.method), "/api/v1"+routerPath) {
			t.Errorf("%s %s is documented but not mounted", strings.ToUpper(op.method), op.path)
		}
		if op.ability == ":" || strings.HasSuffix(op.ability, ":") || strings.HasPrefix(op.ability, ":") {
			t.Errorf("%s %s has no derived ability", strings.ToUpper(op.method), op.path)
		}
	}

	scopes := v1AbilityScopes()
	keys := make(map[string]string, len(scopes))
	for _, scope := range scopes {
		keys[scope] = a.directKey([]string{scope})
	}

	for _, op := range operations {
		op := op
		t.Run(strings.ToUpper(op.method)+" "+op.path, func(t *testing.T) {
			mux := newV1Mux(t, a)
			path := concreteV1Path(op.path)

			allowed := callV1(mux, strings.ToUpper(op.method), path, keys[op.ability])
			if allowed.Code == http.StatusForbidden || allowed.Code == http.StatusUnauthorized {
				t.Fatalf("holding %s was refused: %s", op.ability, allowed.Body.String())
			}

			for _, scope := range scopes {
				if grantSatisfies(scope, op.ability) {
					continue
				}
				res := callV1(mux, strings.ToUpper(op.method), path, keys[scope])
				if res.Code != http.StatusForbidden {
					t.Fatalf("holding %s on an operation requiring %s returned %d, want 403: %s",
						scope, op.ability, res.Code, res.Body.String())
				}
				var body map[string]string
				if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
					t.Fatalf("403 body is not JSON: %s", res.Body.String())
				}
				if body["message"] != abilityDenial(op.ability) {
					t.Fatalf("holding %s returned message %q, want %q", scope, body["message"], abilityDenial(op.ability))
				}
			}
		})
	}
}

// TestEverySectionedV1OperationKeepsItsSectionGate proves the company's section
// kill switch still applies to the machine routes that have one: even a key
// holding the exact ability is refused while the section is disabled. The
// applications themselves continue to enforce staff section permissions.
func TestEverySectionedV1OperationKeepsItsSectionGate(t *testing.T) {
	a := newAPITest(t)
	operations := v1DocumentedOperations(t)

	bySection := map[auth.Section][]v1Operation{}
	for _, op := range operations {
		if op.section != "" {
			bySection[op.section] = append(bySection[op.section], op)
		}
	}
	if len(bySection) < 4 {
		t.Fatalf("expected sectioned resources for customers, vendors, employees, banking and inventory; got %v", bySection)
	}

	keys := map[string]string{}
	for _, op := range operations {
		if op.section != "" {
			if _, ok := keys[op.ability]; !ok {
				keys[op.ability] = a.directKey([]string{op.ability})
			}
		}
	}

	disabled := a.save("site_settings", map[string]any{
		"key": access.SiteSettingDisabledSections, "enabled": true, "value": []string{},
	})
	sections := make([]auth.Section, 0, len(bySection))
	for section := range bySection {
		sections = append(sections, section)
	}
	sort.Slice(sections, func(i, j int) bool { return sections[i] < sections[j] })
	for _, section := range sections {
		disabled.Set("value", []string{string(section)})
		if err := a.app.Save(disabled); err != nil {
			t.Fatal(err)
		}
		mux := newV1Mux(t, a)
		for _, op := range bySection[section] {
			res := callV1(mux, strings.ToUpper(op.method), concreteV1Path(op.path), keys[op.ability])
			if res.Code != http.StatusNotFound {
				t.Fatalf("%s %s with %s disabled returned %d, want 404: %s",
					strings.ToUpper(op.method), op.path, section, res.Code, res.Body.String())
			}
		}
	}

	disabled.Set("value", []string{})
	if err := a.app.Save(disabled); err != nil {
		t.Fatal(err)
	}
}
