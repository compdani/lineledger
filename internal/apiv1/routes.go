package apiv1

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
)

const managementPath = "/api/lineledger/companies/{slug}/api-keys"

// RegisterRoutes installs the supported v1 endpoints and staff key management.
func RegisterRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	keys := NewKeys(policy)
	limiter := newRequestLimits()
	v1 := r.Group("/api/v1")
	// Machine credentials have their own auth and should never reach the native
	// auth parser or activity logs, which can include caller-supplied URLs.
	v1.Unbind(apis.DefaultLoadAuthTokenMiddlewareId, apis.DefaultRejectUnknownTokenMiddlewareId,
		apis.DefaultActivityLoggerMiddlewareId)

	v1.GET("/accounts", resourceRoute(keys, limiter, "accounts", false, listAccounts))
	v1.GET("/accounts/{id}", resourceRoute(keys, limiter, "accounts", false, showAccount))
	v1.POST("/accounts", resourceRoute(keys, limiter, "accounts", true, saveAccount))
	v1.PUT("/accounts/{id}", resourceRoute(keys, limiter, "accounts", true, saveAccount))
	v1.PATCH("/accounts/{id}", resourceRoute(keys, limiter, "accounts", true, saveAccount))
	v1.DELETE("/accounts/{id}", resourceRoute(keys, limiter, "accounts", true, deleteAccount))

	registerAssetCategoryRoutes(v1, keys, limiter)
	registerAssetRoutes(v1, keys, limiter)
	registerTaxAgencyRoutes(v1, keys, limiter)
	registerTaxCodeRoutes(v1, keys, limiter)
	registerTaxReturnRoutes(v1, keys, limiter)
	registerTaxPaymentRoutes(v1, keys, limiter)
	registerJournalEntryRoutes(v1, keys, limiter)
	registerPaymentTermRoutes(v1, keys, limiter)
	registerPaymentMethodRoutes(v1, keys, limiter)
	registerBankReconciliationRoutes(v1, keys, limiter)
	registerDepositRoutes(v1, keys, limiter)
	registerChequeRoutes(v1, keys, limiter)
	registerItemRoutes(v1, keys, limiter)
	registerStockAdjustmentRoutes(v1, keys, limiter)
	registerContactRoutes(v1, keys, limiter)
	registerInvoiceRoutes(v1, keys, limiter)
	registerCreditMemoRoutes(v1, keys, limiter)
	registerReceiptRoutes(v1, keys, limiter)
	registerSalesOrderRoutes(v1, keys, limiter)
	registerBillRoutes(v1, keys, limiter)
	registerBillPaymentRoutes(v1, keys, limiter)
	registerTransferRoutes(v1, keys, limiter)

	management := r.Group(managementPath)
	management.Unbind(apis.DefaultActivityLoggerMiddlewareId)
	management.GET("", keys.listRoute)
	management.POST("", keys.issueRoute)
	management.DELETE("/{id}", keys.revokeRoute)
	RegisterOpenAPIRoute(r)
}

type resourceOperation func(*core.RequestEvent, core.App, *access.AuthorizedTenant, *access.Access) (int, any, error)

func resourceRoute(keys *Keys, limits *requestLimits, resource string, write bool, run resourceOperation) func(*core.RequestEvent) error {
	// Laravel gates these routes by API-key ability alone. An empty section
	// keeps the old shared accounting-section kill switch off this helper.
	return resourceRouteInSection(keys, limits, resource, "", write, run)
}

func resourceRouteInSection(keys *Keys, limits *requestLimits, resource string, section auth.Section, write bool, run resourceOperation) func(*core.RequestEvent) error {
	scope := resource + ":read"
	if write {
		scope = resource + ":write"
	}
	return func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		raw := requestKey(e.Request)
		retry := limits.take(e.RealIP(), raw, time.Now())
		if retry > 0 {
			e.Response.Header().Set("Retry-After", strconv.Itoa(retry))
			return message(e, http.StatusTooManyRequests, "Too Many Attempts.")
		}
		if raw == "" {
			return message(e, http.StatusUnauthorized, "Missing API key")
		}

		var status int
		var data any
		operation := func(app core.App) error {
			principal, err := keys.AuthenticateAPIKey(e.Request.Context(), app, raw)
			if err != nil {
				return err
			}
			principal.SetAuditRequest(e)
			options := access.CompanyAuthOptions{
				AllowedAudiences: []access.ActorKind{access.ActorAPIKey},
				RequiredScopes:   []string{scope},
			}
			if section != "" {
				options.AllSections = []auth.Section{section}
			}
			tenant, err := keys.policy.AuthorizeCompanyByID(app, principal, principal.CompanyID, options)
			if err != nil {
				return err
			}
			if err := touchKeyUsage(app, principal.ActorID); err != nil {
				return err
			}
			status, data, err = run(e, app, tenant, keys.policy)
			return err
		}
		// Bind key verification and the mutation to the same database transaction.
		var err error
		if write {
			err = e.App.RunInTransaction(operation)
		} else {
			err = operation(e.App)
		}
		if errors.Is(err, access.ErrPermissionDenied) {
			return message(e, http.StatusForbidden, fmt.Sprintf("This API key is not permitted to perform the %q action.", scope))
		}
		if err != nil {
			return routeError(e, err, "Invalid API key")
		}
		if status == http.StatusNoContent {
			return e.NoContent(status)
		}
		return e.JSON(status, data)
	}
}

// The v1 credential headers match Laravel precedence.
func requestKey(r *http.Request) string {
	scheme, value, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if strings.EqualFold(scheme, "Bearer") && value != "" {
		return value
	}
	return r.Header.Get("X-Api-Key")
}

func (k *Keys) listRoute(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	staff, err := k.policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return routeError(e, err, "Unauthenticated")
	}
	tenant, err := k.authorizeManager(e.App, staff, e.Request.PathValue("slug"))
	if err != nil {
		return routeError(e, err, "Unauthenticated")
	}
	records, err := e.App.FindRecordsByFilter(CollectionAPIKeys, "company = {:company}", "-created,id", 0, 0,
		dbx.Params{"company": tenant.Company.Id})
	if err != nil {
		return routeError(e, err, "Unauthenticated")
	}
	result := make([]KeyMetadata, 0, len(records))
	for _, rec := range records {
		result = append(result, keyMetadata(rec))
	}
	return e.JSON(http.StatusOK, envelope{Data: result})
}

func (k *Keys) issueRoute(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	staff, err := k.policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return routeError(e, err, "Unauthenticated")
	}
	if err := requirePrivilegedStaff(e); err != nil {
		return routeError(e, err, "Unauthenticated")
	}
	var body KeyInput
	if err := decodeBody(e, &body, true); err != nil {
		return routeError(e, errInvalidKeyInput, "Unauthenticated")
	}
	metadata, raw, err := k.Issue(e.App, staff, e.Request.PathValue("slug"), body)
	if err != nil {
		return routeError(e, err, "Unauthenticated")
	}
	return e.JSON(http.StatusCreated, envelope{Data: struct {
		KeyMetadata
		Plaintext string `json:"plaintext"`
	}{metadata, raw}})
}

func (k *Keys) revokeRoute(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	staff, err := k.policy.AuthenticateRequest(e.App, e)
	if err == nil {
		err = requirePrivilegedStaff(e)
	}
	if err == nil {
		err = k.Revoke(e.App, staff, e.Request.PathValue("slug"), e.Request.PathValue("id"))
	}
	if err != nil {
		return routeError(e, err, "Unauthenticated")
	}
	return e.NoContent(http.StatusNoContent)
}

type envelope struct {
	Data any `json:"data"`
}

type validationError struct {
	fields map[string][]string
}

func (e *validationError) Error() string {
	keys := make([]string, 0, len(e.fields))
	for key := range e.fields {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	var first string
	count := 0
	for _, key := range keys {
		for _, detail := range e.fields[key] {
			if count == 0 {
				first = detail
			}
			count++
		}
	}
	switch count {
	case 0:
		return "The given data was invalid."
	case 1:
		return first
	case 2:
		return first + " (and 1 more error)"
	default:
		return fmt.Sprintf("%s (and %d more errors)", first, count-1)
	}
}

type clientError struct {
	status int
	text   string
}

func (e *clientError) Error() string { return e.text }

func routeError(e *core.RequestEvent, err error, unauthorized string) error {
	var validation *validationError
	var client *clientError
	var locked *editlock.Locked
	switch {
	case errors.As(err, &locked):
		return editlock.WriteAPILocked(e, locked)
	case errors.As(err, &validation):
		return e.JSON(http.StatusUnprocessableEntity, struct {
			Message string              `json:"message"`
			Errors  map[string][]string `json:"errors"`
		}{validation.Error(), validation.fields})
	case errors.As(err, &client):
		return message(e, client.status, client.text)
	case errors.Is(err, auth.ErrRecentAuthRequired):
		return message(e, http.StatusForbidden, "Recent authentication is required for this action.")
	case errors.Is(err, access.ErrUnauthenticated):
		return message(e, http.StatusUnauthorized, unauthorized)
	case errors.Is(err, access.ErrAccessDenied), errors.Is(err, access.ErrCrossTenantRecord), errors.Is(err, access.ErrSectionDisabled):
		return message(e, http.StatusNotFound, "Resource not found.")
	case errors.Is(err, access.ErrMaintenanceMode):
		return message(e, http.StatusServiceUnavailable, "Service temporarily unavailable for maintenance.")
	case errors.Is(err, access.ErrAudienceForbidden), errors.Is(err, access.ErrPermissionDenied),
		errors.Is(err, access.ErrInvalidActor), errors.Is(err, access.ErrAccountIneligible),
		errors.Is(err, access.ErrCompanySetupIncomplete), errors.Is(err, access.ErrLegalAcceptanceRequired):
		return message(e, http.StatusForbidden, "You are not authorized to perform this action.")
	case errors.Is(err, errInvalidKeyInput):
		return message(e, http.StatusUnprocessableEntity, "Provide a valid label, explicit abilities, and an optional future expiry.")
	default:
		e.App.Logger().Error("LineLedger API request failed")
		return message(e, http.StatusInternalServerError, "This request could not be completed.")
	}
}

func requirePrivilegedStaff(e *core.RequestEvent) error {
	scheme, value, _ := strings.Cut(e.Request.Header.Get("Authorization"), " ")
	token := ""
	if strings.EqualFold(scheme, "Bearer") {
		token = strings.TrimSpace(value)
	}
	_, err := auth.RequirePrivilegedStaff(e.App, token, time.Now())
	return err
}

func message(e *core.RequestEvent, status int, text string) error {
	return e.JSON(status, map[string]string{"message": text})
}

// Public write handlers decode into explicit request structs. Unlisted fields
// are ignored, including read-only members a caller copied from a response.
func decodeBody(e *core.RequestEvent, dst any, strict bool) error {
	return decodeBodyExcept(e, dst, strict)
}

func decodeBodyExcept(e *core.RequestEvent, dst any, strict bool, excluded ...string) error {
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 1<<20)
	decoder := json.NewDecoder(e.Request.Body)
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return err
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF || raw[0] != '{' {
		return errors.New("expected one JSON object")
	}
	// Check the whole document before dropping anything. This also catches a
	// duplicate inside an unknown field or in an opaque RawMessage.
	if !jsontext.Value(raw).IsValid() {
		return errors.New("invalid JSON object")
	}
	if len(excluded) != 0 {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return err
		}
		for _, field := range excluded {
			delete(fields, field)
		}
		data, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		raw = data
	}
	return decodeRequestFields(raw, dst, strict)
}

func decodeRequestFields(raw json.RawMessage, dst any, strict bool) error {
	return jsonv2.Unmarshal(raw, dst, json.DefaultOptionsV1(),
		jsonv2.MatchCaseInsensitiveNames(strict), jsonv2.RejectUnknownMembers(strict))
}

// decodeDocumentBody ignores fields reserved for creation on PUT and PATCH.
func decodeDocumentBody(e *core.RequestEvent, dst any, createOnly ...string) error {
	if e.Request.Method != http.MethodPut && e.Request.Method != http.MethodPatch {
		return decodeBody(e, dst, false)
	}
	return decodeBodyExcept(e, dst, false, createOnly...)
}
