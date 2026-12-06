package apiv1

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	apiassets "github.com/compdani/lineledger/api"
	"gopkg.in/yaml.v3"
)

const (
	// OpenAPIPath is the public, unauthenticated contract endpoint.
	OpenAPIPath = "/api/v1/openapi.json"

	openAPIServerPrefix = "/api/v1"
	openAPIXOpsPrefix   = "#/components/x-ops/"
)

// openAPIOperationMethods covers every standard operation key a path item may
// carry. The legacy PHP controller only inlined the five methods it documented,
// but filtering all of them keeps an accidentally added HEAD/OPTIONS operation
// from being advertised without a corresponding mounted route.
var openAPIOperationMethods = []string{
	"get", "put", "post", "delete", "options", "head", "patch", "trace",
}

// openAPIPathParameter matches a path template segment such as {account}.
// The Go v1 router names every record binding {id}; the authored contract keeps
// the resource-specific name so generated clients still see the old shape.
var openAPIPathParameter = regexp.MustCompile(`\{[^}]+\}`)

// RegisterOpenAPIRoute mounts the embedded OpenAPI contract as public JSON.
//
// Integration: call this once after RegisterRoutes has mounted the v1 surface,
// so the router metadata used to filter the document is complete.
func RegisterOpenAPIRoute(r *router.Router[*core.RequestEvent]) {
	// The spec is public. Do not parse caller-supplied credentials or write an
	// activity-log entry (which can include request-derived URLs) for it.
	public := r.Group("")
	public.Unbind(
		apis.DefaultLoadAuthTokenMiddlewareId,
		apis.DefaultRejectUnknownTokenMiddlewareId,
		apis.DefaultActivityLoggerMiddlewareId,
	)
	public.GET(OpenAPIPath, openAPIHandler(r))
}

func openAPIHandler(r *router.Router[*core.RequestEvent]) func(*core.RequestEvent) error {
	// Routes are fixed once the server starts, so build once on first request
	// after every registration has happened. A failure is cached too: retrying
	// a broken embedded contract on every request would only add load.
	var once sync.Once
	var document []byte
	var buildErr error

	return func(e *core.RequestEvent) error {
		once.Do(func() {
			document, buildErr = buildOpenAPIJSON(r)
		})
		if buildErr != nil {
			e.App.Logger().Error("OpenAPI document could not be built", "error", buildErr)
			return message(e, http.StatusInternalServerError, "This request could not be completed.")
		}

		e.Response.Header().Set("Content-Type", "application/json")
		e.Response.WriteHeader(http.StatusOK)
		_, err := e.Response.Write(document)
		return err
	}
}

func buildOpenAPIJSON(r *router.Router[*core.RequestEvent]) ([]byte, error) {
	spec, err := buildOpenAPIDocument(r)
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	// Match the legacy JSON_UNESCAPED_SLASHES response: keep refs and prose
	// readable instead of letting encoding/json escape HTML characters.
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(spec); err != nil {
		return nil, fmt.Errorf("encode openapi document: %w", err)
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func buildOpenAPIDocument(r *router.Router[*core.RequestEvent]) (map[string]any, error) {
	var spec map[string]any
	if err := yaml.Unmarshal(apiassets.OpenAPIYAML, &spec); err != nil {
		return nil, fmt.Errorf("parse embedded openapi contract: %w", err)
	}
	if spec == nil {
		return nil, errors.New("embedded openapi contract is empty")
	}

	if info, ok := spec["info"].(map[string]any); ok {
		if description, ok := info["description"].(string); ok {
			info["description"] = strings.NewReplacer(
				"keys may be restricted to `{domain}:{read|write}` abilities (`sales`, `purchases`, `banking`, `accounting`, `inventory`, `tax`, `settings`). A `write` scope implies the matching `read`. A key with no scopes has full access.",
				"keys require explicit `{resource}:{read|write}` abilities, such as `invoices:read`. A `write` ability implies the matching `read`. Use the explicit `*` ability for full access.",
				"the standard `Retry-After` and `X-RateLimit-*` headers", "a `Retry-After` header",
			).Replace(description)
		}
	}
	inlineOpenAPIXOps(spec)
	filterOpenAPIUnmounted(spec, r)
	return spec, nil
}

// inlineOpenAPIXOps resolves the reusable operation fragments kept under
// components.x-ops. Operation objects cannot be JSON references, so siblings
// (for example a resource-specific summary) override fragment fields, exactly
// like the PHP controller's array_merge($fragment, $siblings).
func inlineOpenAPIXOps(spec map[string]any) {
	components, _ := spec["components"].(map[string]any)
	fragments, _ := components["x-ops"].(map[string]any)
	paths, _ := spec["paths"].(map[string]any)

	for _, rawItem := range paths {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		for _, method := range openAPIOperationMethods {
			operation, ok := item[method].(map[string]any)
			if !ok {
				continue
			}
			ref, _ := operation["$ref"].(string)
			if !strings.HasPrefix(ref, openAPIXOpsPrefix) {
				continue
			}

			resolved := make(map[string]any)
			if fragment, ok := fragments[strings.TrimPrefix(ref, openAPIXOpsPrefix)].(map[string]any); ok {
				for key, value := range fragment {
					resolved[key] = value
				}
			}
			for key, value := range operation {
				if key == "$ref" {
					continue
				}
				resolved[key] = value
			}
			item[method] = resolved
		}
	}

	if components != nil {
		delete(components, "x-ops")
	}
}

// filterOpenAPIUnmounted keeps only operations the router actually mounted.
// Using the live router rather than a hand-maintained resource list means a
// path that is absent from this migration stage cannot be advertised by
// accident, while a later registration plus its contract entry appears without
// an edit here. Parameter names are normalised only for lookup; the served
// document keeps the authored names.
func filterOpenAPIUnmounted(spec map[string]any, r *router.Router[*core.RequestEvent]) {
	paths, _ := spec["paths"].(map[string]any)
	for specPath, rawItem := range paths {
		item, ok := rawItem.(map[string]any)
		if !ok {
			delete(paths, specPath)
			continue
		}
		for _, method := range openAPIOperationMethods {
			if _, ok := item[method]; !ok {
				continue
			}
			if !openAPIOperationMounted(r, method, specPath) {
				delete(item, method)
			}
		}
		if !hasOpenAPIOperation(item) {
			delete(paths, specPath)
		}
	}
}

func hasOpenAPIOperation(item map[string]any) bool {
	for _, method := range openAPIOperationMethods {
		if _, ok := item[method]; ok {
			return true
		}
	}
	return false
}

func openAPIOperationMounted(r *router.Router[*core.RequestEvent], method, specPath string) bool {
	if r == nil {
		return false
	}
	if !strings.HasPrefix(specPath, "/") {
		specPath = "/" + specPath
	}

	// Try the authored template first (a future route may keep the spec's
	// parameter name), then the v1 router's canonical {id} binding.
	if r.HasRoute(strings.ToUpper(method), openAPIServerPrefix+specPath) {
		return true
	}
	return r.HasRoute(strings.ToUpper(method), openAPIServerPrefix+openAPIPathParameter.ReplaceAllString(specPath, "{id}"))
}
