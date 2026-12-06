package access

import (
	"net/http"
	"regexp"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
)

var preferenceKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,119}$`)

// Register binds LineLedger's default access policy hooks and /api/lineledger/me
// route to app. Wire this alongside auth.Register(app) in cmd/lineledger/main.go.
func Register(app core.App) {
	New().Register(app)
}

// Register binds all access policy routes and request boundary hooks to app:
//   - GET /api/lineledger/me (native PocketBase request auth)
//   - Hard denial of /api/batch for this release
//   - Manifest-enforced denial of non-superuser realtime subscriptions to sensitive collections
//   - Live eligibility enforcement on native file token requests and locked file downloads
//   - Strict body allowlist, server-managed user/tenant keys, and live ownership/membership
//     verification on user_preferences native create/update/delete
//   - Live active-link/company enforcement on portal auth collection self reads
func (a *Access) Register(app core.App) {
	if app == nil {
		return
	}

	a.registerRoutes(app)
	a.registerBatchGuard(app)
	a.registerRealtimeGuard(app)
	a.registerFileGuards(app)
	a.registerUserPreferencesGuards(app)
	a.registerPortalLiveReadGuards(app)
}

func (a *Access) registerRoutes(app core.App) {
	app.OnServe().BindFunc(func(se *core.ServeEvent) error {
		se.Router.GET(MePath, a.handleMe)
		se.Router.POST(legalAcceptancePath, a.acceptLegal)
		return se.Next()
	})
}

func (a *Access) registerBatchGuard(app core.App) {
	// Plan item 13: disable native batch for this release. Even if the PocketBase
	// Batch.Enabled setting were toggled in the Dashboard, this hook fails closed.
	app.OnBatchRequest().BindFunc(func(e *core.BatchRequestEvent) error {
		return e.ForbiddenError("Native batch requests are disabled.", nil)
	})
}

func (a *Access) registerRealtimeGuard(app core.App) {
	// Plan item 13: leave application subscriptions disabled for sensitive records.
	// Superusers retain Dashboard functionality; non-superusers may only unsubscribe
	// (empty list) or subscribe to collections explicitly permitted in Manifest().
	app.OnRealtimeSubscribeRequest().BindFunc(func(e *core.RealtimeSubscribeRequestEvent) error {
		if e.HasSuperuserAuth() {
			return e.Next()
		}

		for _, topic := range e.Subscriptions {
			if !isRealtimeTopicAllowed(e.App, topic) {
				return e.ForbiddenError("Realtime subscriptions are disabled for this resource.", nil)
			}
		}

		return e.Next()
	})
}

func isRealtimeTopicAllowed(app core.App, rawTopic string) bool {
	topic := strings.TrimSpace(rawTopic)
	if topic == "" {
		return false
	}
	// Strip optional PocketBase subscription query options (topic?filter=...).
	if idx := strings.IndexByte(topic, '?'); idx >= 0 {
		topic = topic[:idx]
	}
	colRef, _, _ := strings.Cut(topic, "/")
	colRef = strings.TrimSpace(colRef)
	if colRef == "" {
		return false
	}

	col, err := app.FindCachedCollectionByNameOrId(colRef)
	if err != nil || col == nil {
		return false
	}

	policy, ok := PolicyForCollection(col.Name)
	if !ok {
		return false
	}
	return policy.AllowRealtimeSubscriptions
}

func (a *Access) registerFileGuards(app core.App) {
	// Prevent deactivated, unverified, or unlinked accounts from minting short-lived
	// file tokens with a still-unexpired JWT. Superusers stay unaffected.
	app.OnFileTokenRequest().BindFunc(func(e *core.FileTokenRequestEvent) error {
		if e.HasSuperuserAuth() {
			return e.Next()
		}
		if _, err := a.AuthenticateRequest(e.App, e.RequestEvent); err != nil {
			return ToAPIError(e.RequestEvent, err)
		}
		return e.Next()
	})

	// Fail closed on native file downloads for collections whose manifest policy
	// requires custom Go download authorization instead of native file URLs.
	app.OnFileDownloadRequest().BindFunc(func(e *core.FileDownloadRequestEvent) error {
		if e.HasSuperuserAuth() {
			return e.Next()
		}
		if e.Collection == nil {
			return e.NotFoundError("The requested resource wasn't found.", nil)
		}
		policy, ok := PolicyForCollection(e.Collection.Name)
		if !ok || !policy.AllowNativeFileDownloads {
			return e.NotFoundError("The requested resource wasn't found.", nil)
		}
		return e.Next()
	})
}

func (a *Access) registerUserPreferencesGuards(app core.App) {
	prefPolicy, _ := PolicyForCollection(auth.CollectionUserPreferences)

	app.OnRecordCreateRequest(auth.CollectionUserPreferences).BindFunc(transactionalPreferenceWrite(func(e *core.RecordRequestEvent) error {
		principal, err := a.AuthenticateRequest(e.App, e.RequestEvent)
		if err != nil {
			return ToAPIError(e.RequestEvent, err)
		}
		if principal.Kind != ActorStaff {
			return e.ForbiddenError("Only eligible staff accounts may manage preferences.", nil)
		}
		if err := a.checkMaintenance(e.App, principal.SiteAdmin, false); err != nil {
			return ToAPIError(e.RequestEvent, err)
		}
		if err := a.checkStaffLegal(e.App, principal.ActorID, false); err != nil {
			return ToAPIError(e.RequestEvent, err)
		}

		info, err := e.RequestInfo()
		if err != nil {
			return e.BadRequestError("Failed to read preference payload.", err)
		}

		for field := range info.Body {
			if !isFieldAllowed(field, prefPolicy.AllowedCreateFields) {
				return e.BadRequestError("Field "+field+" is not allowed.", nil)
			}
		}

		rawPrefKey, _ := info.Body["pref_key"].(string)
		prefKey := strings.TrimSpace(rawPrefKey)
		if !preferenceKeyPattern.MatchString(prefKey) {
			return e.BadRequestError("Invalid preference key.", nil)
		}

		companyID := ""
		if rawCompany, exists := info.Body["company"]; exists && rawCompany != nil {
			strCompany, ok := rawCompany.(string)
			if !ok {
				return e.BadRequestError("Invalid company reference.", nil)
			}
			companyID = strings.TrimSpace(strCompany)
		}

		if companyID != "" {
			tenant, err := a.AuthorizeCompanyByID(e.App, principal, companyID, CompanyAuthOptions{
				AllowedAudiences: []ActorKind{ActorStaff},
			})
			if err != nil {
				// Return the exact same generic 400 as CreateRule failure so callers
				// cannot distinguish foreign vs nonexistent company IDs.
				return e.BadRequestError("Failed to create record.", nil)
			}
			companyID = tenant.Company.Id
		}

		// Server-managed user and canonical tenant keys.
		e.Record.Set("user", principal.ActorID)
		e.Record.Set("company", companyID)
		e.Record.Set("pref_key", prefKey)

		return e.Next()
	}))

	app.OnRecordUpdateRequest(auth.CollectionUserPreferences).BindFunc(transactionalPreferenceWrite(func(e *core.RecordRequestEvent) error {
		principal, err := a.AuthenticateRequest(e.App, e.RequestEvent)
		if err != nil {
			return ToAPIError(e.RequestEvent, err)
		}
		if principal.Kind != ActorStaff {
			return e.ForbiddenError("Only eligible staff accounts may manage preferences.", nil)
		}
		if err := a.checkMaintenance(e.App, principal.SiteAdmin, false); err != nil {
			return ToAPIError(e.RequestEvent, err)
		}
		if err := a.checkStaffLegal(e.App, principal.ActorID, false); err != nil {
			return ToAPIError(e.RequestEvent, err)
		}

		orig, err := e.App.FindRecordById(e.Collection.Id, e.Record.Id)
		if err != nil || orig.GetString("user") != principal.ActorID {
			return e.NotFoundError("The requested resource wasn't found.", nil)
		}

		origCompany := orig.GetString("company")
		if origCompany != "" {
			if _, err := a.AuthorizeCompanyByID(e.App, principal, origCompany, CompanyAuthOptions{
				AllowedAudiences: []ActorKind{ActorStaff},
			}); err != nil {
				return e.NotFoundError("The requested resource wasn't found.", nil)
			}
		}

		info, err := e.RequestInfo()
		if err != nil {
			return e.BadRequestError("Failed to read preference payload.", err)
		}

		if len(info.Body) == 0 {
			return e.BadRequestError("At least one editable field is required.", nil)
		}
		for field := range info.Body {
			if !isFieldAllowed(field, prefPolicy.AllowedUpdateFields) {
				return e.BadRequestError("Field "+field+" is not allowed.", nil)
			}
		}

		// Defense in depth: re-pin all immutable server-managed keys.
		e.Record.Set("user", orig.GetString("user"))
		e.Record.Set("company", origCompany)
		e.Record.Set("pref_key", orig.GetString("pref_key"))

		return e.Next()
	}))

	app.OnRecordDeleteRequest(auth.CollectionUserPreferences).BindFunc(transactionalPreferenceWrite(func(e *core.RecordRequestEvent) error {
		principal, err := a.AuthenticateRequest(e.App, e.RequestEvent)
		if err != nil {
			return ToAPIError(e.RequestEvent, err)
		}
		if principal.Kind != ActorStaff {
			return e.ForbiddenError("Only eligible staff accounts may manage preferences.", nil)
		}
		if err := a.checkMaintenance(e.App, principal.SiteAdmin, false); err != nil {
			return ToAPIError(e.RequestEvent, err)
		}
		if err := a.checkStaffLegal(e.App, principal.ActorID, false); err != nil {
			return ToAPIError(e.RequestEvent, err)
		}

		live, err := e.App.FindRecordById(e.Collection.Id, e.Record.Id)
		if err != nil || live.GetString("user") != principal.ActorID {
			return e.NotFoundError("The requested resource wasn't found.", nil)
		}
		if companyID := live.GetString("company"); companyID != "" {
			if _, err := a.AuthorizeCompanyByID(e.App, principal, companyID, CompanyAuthOptions{
				AllowedAudiences: []ActorKind{ActorStaff},
			}); err != nil {
				return e.NotFoundError("The requested resource wasn't found.", nil)
			}
		}

		return e.Next()
	}))
}

// Keep the live policy checks and native preference mutation in the same write transaction.
// PocketBase defers native record responses until the transaction commits.
func transactionalPreferenceWrite(handler func(*core.RecordRequestEvent) error) func(*core.RecordRequestEvent) error {
	return func(e *core.RecordRequestEvent) error {
		if e.HasSuperuserAuth() {
			return e.Next()
		}
		app := e.App
		return app.RunInTransaction(func(txApp core.App) error {
			e.App = txApp
			defer func() { e.App = app }()
			return handler(e)
		})
	}
}

func (a *Access) registerPortalLiveReadGuards(app core.App) {
	// Reinforce native portal self list/view rules with live portal_contact_links
	// + active non-deleted company verification (covers direct company deletion
	// even if has_active_link was not yet synchronized).
	app.OnRecordsListRequest(auth.CollectionCustomerPortal, auth.CollectionEmployeePortal).BindFunc(func(e *core.RecordsListRequestEvent) error {
		if e.HasSuperuserAuth() || e.Auth == nil {
			return e.Next()
		}
		if _, err := a.AuthenticateRequest(e.App, e.RequestEvent); err != nil {
			return e.JSON(http.StatusOK, map[string]any{
				"page":       1,
				"perPage":    30,
				"totalItems": 0,
				"totalPages": 0,
				"items":      []any{},
			})
		}
		return e.Next()
	})

	app.OnRecordViewRequest(auth.CollectionCustomerPortal, auth.CollectionEmployeePortal).BindFunc(func(e *core.RecordRequestEvent) error {
		if e.HasSuperuserAuth() || e.Auth == nil {
			return e.Next()
		}
		if _, err := a.AuthenticateRequest(e.App, e.RequestEvent); err != nil {
			return e.NotFoundError("The requested resource wasn't found.", nil)
		}
		return e.Next()
	})
}
