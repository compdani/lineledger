package editlock

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
)

var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9]{40}$`)

// Register mounts the staff lease routes once PocketBase serves. policy nil
// uses access.New. Call it from OnServe wiring; do not also Mount the same router.
func Register(app core.App, policy *access.Access) {
	if app == nil {
		return
	}
	manager := New(policy, nil)
	app.OnServe().BindFunc(func(se *core.ServeEvent) error {
		Mount(se.Router, manager)
		return se.Next()
	})
}

// Mount attaches acquire, heartbeat, and release. The group does not use the
// activity logger, so lease tokens in request bodies are not written to it.
func Mount(r *router.Router[*core.RequestEvent], m *Manager) {
	if r == nil || m == nil {
		return
	}
	beacons := r.Group("/api/lineledger/edit-locks")
	beacons.Unbind(apis.DefaultActivityLoggerMiddlewareId)
	beacons.POST("/heartbeat", m.heartbeatRoute)
	beacons.POST("/release", m.releaseRoute)

	acquire := r.Group("/api/lineledger/companies/{slug}/edit-locks")
	acquire.Unbind(apis.DefaultActivityLoggerMiddlewareId)
	acquire.POST("", m.acquireRoute)
}

// WriteAPILocked writes the machine-client 423. The body is only the safe
// message, and Retry-After is the whole seconds left on the lease (at least 1).
func WriteAPILocked(e *core.RequestEvent, locked *Locked) error {
	if e == nil || locked == nil {
		return nil
	}
	retry := locked.RetryAfterSeconds
	if retry < 1 {
		retry = 1
	}
	e.Response.Header().Set("Retry-After", strconv.Itoa(retry))
	e.Response.Header().Set("Cache-Control", "no-store")
	return e.JSON(http.StatusLocked, struct {
		Message string `json:"message"`
	}{locked.ClientSafeMessage()})
}

func (m *Manager) acquireRoute(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	staff, err := m.policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return writeRouteError(e, err)
	}
	var body struct {
		Resource string `json:"resource"`
		RecordID string `json:"record_id"`
		TakeOver bool   `json:"take_over"`
	}
	if err := decodeJSON(e, &body); err != nil {
		return writeRouteError(e, invalid("The given data was invalid.", map[string][]string{
			"resource": {"A resource and record are required."},
		}))
	}
	if strings.TrimSpace(body.RecordID) == "" || strings.TrimSpace(body.Resource) == "" {
		fields := map[string][]string{}
		if strings.TrimSpace(body.Resource) == "" {
			fields["resource"] = []string{"A resource is required."}
		}
		if strings.TrimSpace(body.RecordID) == "" {
			fields["record_id"] = []string{"A record is required."}
		}
		return writeRouteError(e, invalid("The given data was invalid.", fields))
	}
	sections, supported := RequiredStaffSections(body.Resource)
	if !supported || !Supports(body.Resource) {
		return writeRouteError(e, invalid("The given data was invalid.", map[string][]string{
			"resource": {"This record cannot be locked."},
		}))
	}
	opts := access.CompanyAuthOptions{AllowedAudiences: []access.ActorKind{access.ActorStaff}}
	if len(sections) == 1 {
		opts.AllSections = sections
	} else {
		opts.AnySection = sections
	}
	tenant, err := m.policy.AuthorizeCompanyBySlug(e.App, staff, e.Request.PathValue("slug"), opts)
	if err != nil {
		return writeRouteError(e, err)
	}
	result, err := m.Acquire(e.App, staff.ActorID, tenant.Company.Id, body.Resource, body.RecordID, body.TakeOver)
	if err != nil {
		return writeRouteError(e, err)
	}
	return e.JSON(http.StatusOK, acquirePayload(body.Resource, result))
}

func (m *Manager) heartbeatRoute(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	staff, err := m.policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return writeRouteError(e, err)
	}
	var body struct {
		Token  string `json:"token"`
		Active bool   `json:"active"`
	}
	if err := decodeJSON(e, &body); err != nil || !tokenPattern.MatchString(body.Token) {
		return writeRouteError(e, invalid("The given data was invalid.", map[string][]string{
			"token": {"The token must be 40 characters."},
		}))
	}
	beat, err := m.Heartbeat(e.App, staff.ActorID, body.Token, body.Active)
	if err != nil {
		return writeRouteError(e, err)
	}
	return e.JSON(http.StatusOK, beat)
}

func (m *Manager) releaseRoute(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	staff, err := m.policy.AuthenticateRequest(e.App, e)
	if err != nil {
		return writeRouteError(e, err)
	}
	token := releaseToken(e)
	if len(token) == tokenLength {
		if err := m.Release(e.App, staff.ActorID, token); err != nil {
			return writeRouteError(e, err)
		}
	}
	return e.NoContent(http.StatusNoContent)
}

func acquirePayload(resource string, result Result) map[string]any {
	if result.Disabled {
		return map[string]any{"acquired": true, "enabled": false}
	}
	noun := result.Noun
	if noun == "" {
		noun = Noun(resource)
	}
	payload := map[string]any{
		"acquired": result.Acquired,
		"noun":     noun,
	}
	if result.Acquired {
		payload["token"] = result.Token
		payload["version"] = result.Version
		if result.HasChangedAt {
			payload["changed_at_ms"] = result.ChangedAtMs
		}
		return payload
	}
	holder := map[string]any{"name": "Someone"}
	message := "Someone is editing this " + noun + ". Try again when they're done."
	if result.Holder != nil {
		if result.Holder.Name != "" {
			holder["name"] = result.Holder.Name
		}
		holder["expires_at_ms"] = result.Holder.ExpiresAtMs
		message = result.Holder.Name + " is editing this " + noun + ". Try again when they're done."
		if result.Holder.Name == "" {
			message = "Someone is editing this " + noun + ". Try again when they're done."
		}
	}
	payload["holder"] = holder
	payload["message"] = message
	return payload
}

func releaseToken(e *core.RequestEvent) string {
	contentType := e.Request.Header.Get("Content-Type")
	if strings.Contains(contentType, "application/json") {
		var body struct {
			Token string `json:"token"`
		}
		if err := decodeJSON(e, &body); err != nil {
			return ""
		}
		return body.Token
	}
	if err := e.Request.ParseForm(); err != nil {
		return ""
	}
	return e.Request.PostFormValue("token")
}

func decodeJSON(e *core.RequestEvent, dst any) error {
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 1<<20)
	decoder := json.NewDecoder(e.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF {
		return errors.New("expected one JSON object")
	}
	return nil
}

type invalidData struct {
	message string
	fields  map[string][]string
}

func (e *invalidData) Error() string { return e.message }

func invalid(message string, fields map[string][]string) error {
	return &invalidData{message: message, fields: fields}
}

func writeRouteError(e *core.RequestEvent, err error) error {
	var invalidErr *invalidData
	switch {
	case errors.As(err, &invalidErr):
		return e.JSON(http.StatusUnprocessableEntity, struct {
			Message string              `json:"message"`
			Errors  map[string][]string `json:"errors"`
		}{invalidErr.message, invalidErr.fields})
	case errors.Is(err, ErrTakeoverForbidden):
		return message(e, http.StatusForbidden, ErrTakeoverForbidden.Error())
	case errors.Is(err, ErrUnsupportedResource):
		return e.JSON(http.StatusUnprocessableEntity, struct {
			Message string              `json:"message"`
			Errors  map[string][]string `json:"errors"`
		}{"The given data was invalid.", map[string][]string{"resource": {"This record cannot be locked."}}})
	case errors.Is(err, access.ErrUnauthenticated):
		return message(e, http.StatusUnauthorized, "Unauthenticated")
	case errors.Is(err, access.ErrAccessDenied), errors.Is(err, access.ErrCrossTenantRecord), errors.Is(err, access.ErrSectionDisabled):
		return message(e, http.StatusNotFound, "Resource not found.")
	case errors.Is(err, access.ErrMaintenanceMode):
		return message(e, http.StatusServiceUnavailable, "Service temporarily unavailable for maintenance.")
	case errors.Is(err, access.ErrAudienceForbidden), errors.Is(err, access.ErrPermissionDenied),
		errors.Is(err, access.ErrInvalidActor), errors.Is(err, access.ErrAccountIneligible),
		errors.Is(err, access.ErrCompanySetupIncomplete), errors.Is(err, access.ErrLegalAcceptanceRequired),
		errors.Is(err, access.ErrSectionForbidden):
		return message(e, http.StatusForbidden, "You are not authorized to perform this action.")
	default:
		e.App.Logger().Error("edit lock request failed", "error", err)
		return message(e, http.StatusInternalServerError, "This request could not be completed.")
	}
}

func message(e *core.RequestEvent, status int, text string) error {
	return e.JSON(status, map[string]string{"message": text})
}
