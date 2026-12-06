package web

import (
	"net/http"
	"regexp"
	"slices"
	"sync"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
)

// The forms Laravel gives a closed-period override (HandlesPeriodLockOverride),
// for saving and posting only. The journal form's "save changes" is a PATCH of
// a posted entry, the one save Laravel routes through the trait that is not a
// POST or PUT.
var periodOverrideForms = regexp.MustCompile(`^` + regexp.QuoteMeta(APIPrefix) + `/companies/[^/]+/(bill-payments|bills|cheques|credit-memos|deposits|expenses|invoices|journal-entries|customer-receipts|reimbursements|sales-receipts|transfers|vendor-credits)(/[0-9]+)?(/payments)?(/actions/(post|update))?$`)
var periodOverrideJournalSave = regexp.MustCompile(`^` + regexp.QuoteMeta(APIPrefix) + `/companies/[^/]+/journal-entries/[0-9]+$`)

const (
	periodOverrideHeader = "X-Period-Override"
	periodLockedHeader   = "X-Period-Locked"
	periodOverrideTTL    = 5 * time.Minute
)

type periodOverrideGrant struct {
	user, company, session, mode, lockDate string
	expires                                time.Time
}

// periodOverrides holds confirmed overrides until the one request that uses
// them. They live in memory: a restart only makes the user confirm again.
type periodOverrides struct {
	mu     sync.Mutex
	grants map[string]periodOverrideGrant
}

func (o *periodOverrides) issue(grant periodOverrideGrant) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := time.Now()
	for key, old := range o.grants {
		if now.After(old.expires) {
			delete(o.grants, key)
		}
	}
	token := security.RandomString(48)
	grant.expires = now.Add(periodOverrideTTL)
	o.grants[token] = grant
	return token
}

func (o *periodOverrides) take(token string) (periodOverrideGrant, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	grant, ok := o.grants[token]
	delete(o.grants, token)
	return grant, ok && time.Now().Before(grant.expires)
}

func periodLockMode(company *core.Record) string {
	if company.GetString("lock_mode") == "warn" {
		return "warn"
	}
	return "block"
}

// RegisterPeriodOverrideRoutes lets a form post into the closed period after
// the user confirms it. In warn mode anyone who can use the form confirms. In
// block mode an owner or admin re-enters the account password; an emailed code
// or an earlier confirmation never replaces it. Nothing but these forms can use
// it: the REST API, AI apps and background jobs always meet the lock.
func RegisterPeriodOverrideRoutes(r *router.Router[*core.RequestEvent], policy *access.Access) {
	overrides := &periodOverrides{grants: map[string]periodOverrideGrant{}}
	limiter := newMinuteLimiter(passwordAttemptsPerMinute)

	r.BindFunc(func(e *core.RequestEvent) error {
		method := e.Request.Method
		path := e.Request.URL.Path
		form := periodOverrideForms.MatchString(path)
		if method == http.MethodPatch {
			form = periodOverrideJournalSave.MatchString(path)
		}
		if e.Auth == nil || method != http.MethodPost && method != http.MethodPut && method != http.MethodPatch || !form {
			return e.Next()
		}
		var grant periodOverrideGrant
		granted := false
		if token := e.Request.Header.Get(periodOverrideHeader); token != "" {
			grant, granted = overrides.take(token)
		}
		session := auth.TokenFingerprint(bearerToken(e))
		path, user := e.Request.URL.Path, e.Auth.Id
		confirmation := security.RandomString(20)
		decide := func(app core.App, company *core.Record, role auth.CompanyRole, date string) error {
			mode, lockDate := periodLockMode(company), company.GetString("lock_date")
			allowed := granted && grant.user == user && grant.session == session && grant.company == company.Id &&
				grant.mode == mode && grant.lockDate == lockDate &&
				(mode == "warn" || role.IsAtLeast(auth.RoleAdmin))
			if !allowed {
				if mode == "warn" || role.IsAtLeast(auth.RoleAdmin) {
					e.Response.Header().Set(periodLockedHeader, mode)
				}
				return access.ErrAccessDenied
			}
			if !app.IsTransactional() {
				return nil
			}
			// One audit row per date, committed with the posting. Looked up in the
			// transaction itself, so a retried posting records it again.
			seen, err := app.CountRecords("ll_audit_rows", dbx.HashExp{"company": company.Id, "action": "period.lock_overridden"},
				dbx.Like("payload", confirmation), dbx.Like("payload", `["`+date+`"]`))
			if err != nil || seen > 0 {
				return err
			}
			return audit.Append(app, audit.Event{
				RequestDetails: access.AuditRequestDetails(e),
				CompanyID:      company.Id, ActorCollection: auth.CollectionUsers, ActorID: user,
				Action: "period.lock_overridden", ResourceType: "company", ResourceID: company.Id, OccurredAt: time.Now().UTC(),
				Payload: map[string]any{"mode": mode, "lock_date": lockDate, "dates": []string{date},
					"form": path, "action": method, "confirmation": confirmation},
			})
		}
		e.Set(access.PeriodLockKey, decide)
		return e.Next()
	})

	r.POST(APIPrefix+"/companies/{slug}/period-override", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		actor, err := policy.AuthenticateRequest(e.App, e)
		if err != nil {
			return access.ToAPIError(e, err)
		}
		tenant, err := policy.AuthorizeCompanyBySlug(e.App, actor, e.Request.PathValue("slug"), access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorStaff},
		})
		if err != nil {
			return access.ToAPIError(e, err)
		}
		var body struct {
			Password string `json:"password"`
		}
		if err := decodeStrictJSON(e, &body); err != nil {
			return err
		}
		lockDate, mode := tenant.Company.GetString("lock_date"), periodLockMode(tenant.Company)
		if lockDate == "" {
			return e.BadRequestError("The books are not closed.", nil)
		}
		session := bearerToken(e)
		if mode == "block" {
			if !slices.Contains([]auth.CompanyRole{auth.RoleOwner, auth.RoleAdmin}, tenant.Principal.Role) {
				return e.ForbiddenError("Only an owner or admin can override a closed period.", nil)
			}
			if !limiter.allow(actor.ActorID, time.Now()) {
				e.Response.Header().Set("Retry-After", "60")
				return e.TooManyRequestsError("Too many password attempts. Try again in a minute.", nil)
			}
			user, err := e.App.FindRecordById(auth.CollectionUsers, actor.ActorID)
			if err != nil {
				return e.UnauthorizedError("Authentication is required.", nil)
			}
			if body.Password == "" || !user.ValidatePassword(body.Password) {
				return passwordChallengeError(e, auth.ErrPasswordIncorrect)
			}
		}
		token := overrides.issue(periodOverrideGrant{
			user: actor.ActorID, company: tenant.Company.Id, session: auth.TokenFingerprint(session),
			mode: mode, lockDate: lockDate,
		})
		return e.JSON(http.StatusOK, map[string]string{"token": token})
	})
}
