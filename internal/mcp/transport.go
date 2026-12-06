package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/apiv1"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/oauth"
)

const (
	QAPath        = oauth.QAPath
	ActionsPath   = oauth.ActionsPath
	maxBodyBytes  = 256 << 10
	latestVersion = "2026-07-28"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// MarshalJSON always writes exactly one of result and error. omitempty would
// drop an empty result such as ping's {}, which JSON-RPC requires.
func (r rpcResponse) MarshalJSON() ([]byte, error) {
	if r.Error != nil {
		return json.Marshal(struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Error   *rpcError       `json:"error"`
		}{r.JSONRPC, r.ID, r.Error})
	}
	return json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result"`
	}{r.JSONRPC, r.ID, r.Result})
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResult struct {
	Content []textContent `json:"content"`
	IsError bool          `json:"isError"`
}

func toolText(text string, failed bool) toolResult {
	return toolResult{Content: []textContent{{Type: "text", Text: text}}, IsError: failed}
}

type tool struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	InputSchema any    `json:"inputSchema"`
	run         func(context.Context, core.App, *access.AuthorizedTenant, arguments) (string, error)
	abilities   []string
	sections    []auth.Section
}

type arguments map[string]json.RawMessage

type server struct {
	name, instructions string
	tools              []tool
	policy             *access.Access
	resources          []resource
	prompts            []prompt
}

type transport struct {
	policy *access.Access
	keys   access.APIKeyAuthenticator
	oauth  *oauth.Service
}

func RegisterRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	oauthService := oauth.New(policy)
	oauthService.RegisterRoutes(r)
	t := transport{policy: policy, keys: apiv1.NewKeys(policy), oauth: oauthService}
	group := r.Group("/mcp")
	// Credentials are validated by this protocol. The activity logger may
	// include caller-controlled query parameters in log records.
	group.Unbind(apis.DefaultLoadAuthTokenMiddlewareId, apis.DefaultRejectUnknownTokenMiddlewareId,
		apis.DefaultActivityLoggerMiddlewareId, apis.DefaultWWWRedirectMiddlewareId)
	qa, actions := readServer(policy), actionServer(policy)
	// One route per method: a methodless pattern conflicts with the SPA's
	// "GET /{path...}" and panics when the production router is built.
	for _, method := range oauth.Methods {
		group.Route(method, "/business", t.route(qa, false))
		group.Route(method, "/business-actions", t.route(actions, false))
		group.Route(method, "/business/{company}", t.route(qa, true))
		group.Route(method, "/business-actions/{company}", t.route(actions, true))
	}
}

func (t transport) route(s server, scoped bool) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		r := e.Request
		w := e.Response
		w.Header().Set("Cache-Control", "no-store")
		if !oauth.ValidRequestSite(r, e.App) {
			return e.JSON(http.StatusForbidden, map[string]string{"error": "Invalid request host or origin."})
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			return e.NoContent(http.StatusMethodNotAllowed)
		}
		if r.URL.RawQuery != "" || r.URL.EscapedPath() != r.URL.Path {
			return e.NoContent(http.StatusBadRequest)
		}
		values := r.Header.Values("Authorization")
		scheme, key, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if len(values) != 1 || !strings.EqualFold(scheme, "Bearer") || key == "" {
			return unauthorized(e, scoped)
		}
		authenticate := func(app core.App) (*access.AuthorizedTenant, string, error) {
			if scoped {
				tenant, id, err := t.oauth.Authenticate(r.Context(), app, key, r.URL.Path)
				if err == nil {
					tenant.Principal.SetAuditRequest(e)
				}
				return tenant, id, err
			}
			principal, err := t.keys.AuthenticateAPIKey(r.Context(), app, key)
			if err != nil {
				return nil, "", err
			}
			principal.SetAuditRequest(e)
			tenant, err := t.policy.AuthorizeCompanyByID(app, principal, principal.CompanyID,
				access.CompanyAuthOptions{AllowedAudiences: []access.ActorKind{access.ActorAPIKey}})
			return tenant, principal.ActorID, err
		}
		tenant, _, err := authenticate(e.App)
		if err != nil {
			return unauthorized(e, scoped)
		}
		e.Request = r.WithContext(context.WithValue(r.Context(), authenticateKey{}, authenticateFunc(authenticate)))
		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaType != "application/json" {
			return e.NoContent(http.StatusUnsupportedMediaType)
		}
		if r.ContentLength > maxBodyBytes {
			return e.NoContent(http.StatusRequestEntityTooLarge)
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				return e.NoContent(http.StatusRequestEntityTooLarge)
			}
			return e.NoContent(http.StatusBadRequest)
		}
		return s.dispatch(e, tenant, body)
	}
}

func unauthorized(e *core.RequestEvent, scoped bool) error {
	value := `Bearer realm="LineLedger MCP"`
	if scoped {
		if resource := oauth.MetadataURL(e.App, e.Request.URL.Path); resource != "" {
			value += `, resource_metadata="` + resource + `"`
		}
	}
	e.Response.Header().Set("WWW-Authenticate", value)
	return e.NoContent(http.StatusUnauthorized)
}

func (s server) dispatch(e *core.RequestEvent, tenant *access.AuthorizedTenant, body []byte) error {
	var req rpcRequest
	if !json.Valid(body) {
		return respondError(e, http.StatusBadRequest, nil, -32700, "Parse error")
	}
	if json.Unmarshal(body, &req) != nil || req.JSONRPC != "2.0" || req.Method == "" || !validID(req.ID) {
		return respondError(e, http.StatusBadRequest, nil, -32600, "Invalid request")
	}
	if !s.validProtocol(e.Request, req) {
		return respondError(e, http.StatusBadRequest, req.ID, -32020, "Invalid MCP protocol metadata")
	}
	if req.ID == nil {
		return e.NoContent(http.StatusAccepted)
	}
	result, rpcErr := s.handle(e, tenant, req)
	if rpcErr != nil {
		return respondError(e, http.StatusOK, req.ID, rpcErr.Code, rpcErr.Message)
	}
	return e.JSON(http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result})
}

func validID(id json.RawMessage) bool {
	if len(id) == 0 || id[0] == '"' || bytes.Equal(id, []byte("null")) {
		return true
	}
	var n json.Number
	return json.Unmarshal(id, &n) == nil
}

func respondError(e *core.RequestEvent, status int, id json.RawMessage, code int, message string) error {
	return e.JSON(status, rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{code, message}})
}

func (s server) validProtocol(r *http.Request, req rpcRequest) bool {
	version := r.Header.Get("MCP-Protocol-Version")
	var params struct {
		Name string `json:"name"`
		URI  string `json:"uri"`
		Meta struct {
			Version string `json:"io.modelcontextprotocol/protocolVersion"`
		} `json:"_meta"`
	}
	if len(req.Params) != 0 {
		_ = json.Unmarshal(req.Params, &params)
	}
	if version != latestVersion && params.Meta.Version != latestVersion {
		return version == "" || version == "2025-03-26" || version == "2025-06-18" || version == "2025-11-25"
	}
	if version != latestVersion || params.Meta.Version != latestVersion ||
		r.Header.Get("Mcp-Method") != req.Method {
		return false
	}
	switch req.Method {
	case "tools/call", "prompts/get":
		return params.Name != "" && params.Name == r.Header.Get("Mcp-Name")
	case "resources/read":
		return params.URI != "" && params.URI == r.Header.Get("Mcp-Name")
	default:
		return true
	}
}

func (s server) handle(e *core.RequestEvent, tenant *access.AuthorizedTenant, req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var params struct {
			Version string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &params) != nil {
			return nil, &rpcError{-32602, "Invalid parameters"}
		}
		switch params.Version {
		case "2025-03-26", "2025-06-18", "2025-11-25":
		default:
			params.Version = "2025-11-25"
		}
		capabilities := map[string]any{"tools": map[string]any{}}
		if s.resources != nil {
			capabilities["resources"] = map[string]any{}
		}
		if s.prompts != nil {
			capabilities["prompts"] = map[string]any{}
		}
		return map[string]any{
			"protocolVersion": params.Version,
			"capabilities":    capabilities,
			"serverInfo":      map[string]string{"name": s.name, "version": "1.4.4"},
			"instructions":    s.instructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.tools}, nil
	case "resources/list":
		if s.resources == nil {
			break
		}
		return map[string]any{"resources": s.resources}, nil
	case "resources/templates/list":
		if s.resources == nil {
			break
		}
		return map[string]any{"resourceTemplates": []any{}}, nil
	case "resources/read":
		if s.resources == nil {
			break
		}
		return s.readResource(e, tenant, req.Params)
	case "prompts/list":
		if s.prompts == nil {
			break
		}
		return map[string]any{"prompts": s.prompts}, nil
	case "prompts/get":
		if s.prompts == nil {
			break
		}
		return s.getPrompt(e, tenant, req.Params)
	case "tools/call":
		var input struct {
			Name      string    `json:"name"`
			Arguments arguments `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &input) != nil || input.Name == "" {
			return nil, &rpcError{-32602, "Invalid parameters"}
		}
		for _, tool := range s.tools {
			if tool.Name != input.Name {
				continue
			}
			if s.allowed(e.App, tenant, tool.abilities, tool.sections) {
				message, err := tool.run(e.Request.Context(), e.App, tenant, input.Arguments)
				var refusal *actionError
				if errors.As(err, &refusal) {
					return toolText(refusal.Error(), true), nil
				}
				if errors.Is(err, errInvalidArguments) {
					if message == "" {
						message = errInvalidArguments.Error()
					}
					return toolText(message, true), nil
				}
				if err != nil {
					return toolText("The request could not be completed.", true), nil
				}
				return toolText(message, false), nil
			}
			return toolText("This credential does not have permission to use this tool.", true), nil
		}
		return nil, &rpcError{-32602, "Unknown tool"}
	}
	return nil, &rpcError{-32601, "Method not found"}
}

func (s server) allowed(app core.App, tenant *access.AuthorizedTenant, abilities []string, sections []auth.Section) bool {
	switch tenant.Principal.Kind {
	case access.ActorAPIKey:
		for _, ability := range abilities {
			if tenant.Principal.HasScope(ability) {
				return true
			}
		}
		return len(abilities) == 0
	case access.ActorStaff:
		_, err := s.policy.AuthorizeCompanyByID(app, tenant.Principal, tenant.Company.Id, access.CompanyAuthOptions{AnySection: sections})
		return err == nil
	default:
		return false
	}
}
