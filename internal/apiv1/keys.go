package apiv1

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
)

const CollectionAPIKeys = "company_api_keys"

const keyPrefix = "ll_live_"

var errInvalidKeyInput = errors.New("invalid API key settings")

// Keys authenticates v1 credentials and manages them under live staff policy.
type Keys struct {
	policy *access.Access
}

func NewKeys(policy *access.Access) *Keys {
	if policy == nil {
		policy = access.New()
	}
	return &Keys{policy: policy}
}

var _ access.APIKeyAuthenticator = (*Keys)(nil)

type KeyInput struct {
	Label     string     `json:"label"`
	Abilities []string   `json:"abilities"`
	ExpiresAt *time.Time `json:"expires_at"`
}

type KeyMetadata struct {
	ID         string     `json:"id"`
	Label      string     `json:"label"`
	LastFour   string     `json:"last_four"`
	Abilities  []string   `json:"abilities"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

// Issue returns the plaintext only after persisting its hash and committing the
// audit row. An explicit "*" grant is required for unrestricted tenant access.
func (k *Keys) Issue(app core.App, manager *access.Principal, slug string, input KeyInput) (KeyMetadata, string, error) {
	var metadata KeyMetadata
	var plaintext string
	err := app.RunInTransaction(func(txApp core.App) error {
		tenant, err := k.authorizeManager(txApp, manager, slug)
		if err != nil {
			return err
		}
		label := strings.TrimSpace(input.Label)
		scopes, ok := validatedAbilities(input.Abilities)
		now := types.NowDateTime()
		if !ok || label == "" || utf8.RuneCountInString(label) > 80 || strings.ContainsFunc(label, unicode.IsControl) {
			return errInvalidKeyInput
		}
		var expiry types.DateTime
		if input.ExpiresAt != nil {
			expiry, err = types.ParseDateTime(input.ExpiresAt.UTC().Truncate(time.Millisecond))
			if err != nil || !expiry.After(now) {
				return errInvalidKeyInput
			}
		}
		var random [32]byte
		if _, err := rand.Read(random[:]); err != nil {
			return err
		}
		plaintext = keyPrefix + base64.RawURLEncoding.EncodeToString(random[:])
		col, err := txApp.FindCollectionByNameOrId(CollectionAPIKeys)
		if err != nil {
			return err
		}
		rec := core.NewRecord(col)
		rec.Set("company", tenant.Company.Id)
		rec.Set("created_by", tenant.Principal.ActorID)
		rec.Set("label", label)
		rec.Set("token_hash", digest(plaintext))
		rec.Set("last_four", plaintext[len(plaintext)-4:])
		rec.Set("abilities", scopes)
		rec.Set("expires_at", expiry)
		if err := txApp.Save(rec); err != nil {
			return err
		}
		if err := auditKeyChange(txApp, tenant, rec.Id, "api_key.created"); err != nil {
			return err
		}
		metadata = keyMetadata(rec)
		return nil
	})
	if err != nil {
		return KeyMetadata{}, "", err
	}
	return metadata, plaintext, nil
}

func (k *Keys) Revoke(app core.App, manager *access.Principal, slug, id string) error {
	return app.RunInTransaction(func(txApp core.App) error {
		tenant, err := k.authorizeManager(txApp, manager, slug)
		if err != nil {
			return err
		}
		rec, err := k.policy.LoadCompanyScopedRecord(txApp, tenant, CollectionAPIKeys, id, "company")
		if err != nil {
			return err
		}
		if !rec.GetDateTime("revoked_at").IsZero() {
			return nil
		}
		rec.Set("revoked_at", types.NowDateTime())
		if err := txApp.Save(rec); err != nil {
			return err
		}
		return auditKeyChange(txApp, tenant, rec.Id, "api_key.revoked")
	})
}

func (k *Keys) authorizeManager(app core.App, manager *access.Principal, slug string) (*access.AuthorizedTenant, error) {
	return k.policy.AuthorizeCompanyBySlug(app, manager, slug, access.CompanyAuthOptions{
		MinRole: auth.RoleAdmin,
	})
}

// AuthenticateAPIKey validates the exact v1 key format and reloads revocation,
// expiry, abilities, and the active company from storage on every call.
func (k *Keys) AuthenticateAPIKey(ctx context.Context, app core.App, rawKey string) (*access.Principal, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(rawKey, keyPrefix) {
		return nil, access.ErrUnauthenticated
	}
	encoded := strings.TrimPrefix(rawKey, keyPrefix)
	if len(encoded) != base64.RawURLEncoding.EncodedLen(32) || strings.ContainsAny(encoded, "\r\n") {
		return nil, access.ErrUnauthenticated
	}
	if _, err := base64.RawURLEncoding.Strict().DecodeString(encoded); err != nil {
		return nil, access.ErrUnauthenticated
	}
	rec, err := app.FindFirstRecordByFilter(CollectionAPIKeys, "token_hash = {:hash}", dbx.Params{"hash": digest(rawKey)})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrUnauthenticated
	}
	if err != nil {
		return nil, err
	}
	now := types.NowDateTime()
	expiry := rec.GetDateTime("expires_at")
	scopes, ok := recordAbilities(rec)
	if !ok || rec.GetString("revoked_at") != "" || (rec.GetString("expires_at") != "" && !expiry.After(now)) {
		return nil, access.ErrUnauthenticated
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	principal, err := access.NewAPIKeyPrincipal(app, rec.Id, rec.GetString("company"), scopes)
	if errors.Is(err, access.ErrAccessDenied) || errors.Is(err, access.ErrInvalidActor) {
		return nil, access.ErrUnauthenticated
	}
	return principal, err
}

func touchKeyUsage(app core.App, id string) error {
	now := types.NowDateTime()
	// Bound write traffic and update only this timestamp, so a concurrent revoke
	// can never be overwritten by an older copy of the key record.
	_, err := app.DB().NewQuery("UPDATE " + CollectionAPIKeys + `
		SET last_used_at = {:now}
		WHERE id = {:id} AND revoked_at = '' AND last_used_at <= {:cutoff}
	`).Bind(dbx.Params{"now": now, "id": id, "cutoff": now.Add(-time.Minute)}).Execute()
	return err
}

func digest(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func keyMetadata(rec *core.Record) KeyMetadata {
	scopes, _ := recordAbilities(rec)
	return KeyMetadata{
		ID: rec.Id, Label: rec.GetString("label"), LastFour: rec.GetString("last_four"),
		Abilities: scopes,
		CreatedAt: rec.GetDateTime("created").Time(), ExpiresAt: recordTime(rec, "expires_at"),
		RevokedAt: recordTime(rec, "revoked_at"), LastUsedAt: recordTime(rec, "last_used_at"),
	}
}

func recordTime(rec *core.Record, name string) *time.Time {
	value := rec.GetDateTime(name)
	if value.IsZero() {
		return nil
	}
	t := value.Time()
	return &t
}

func auditKeyChange(app core.App, tenant *access.AuthorizedTenant, keyID, action string) error {
	return audit.Append(app, audit.Event{
		RequestDetails: tenant.Principal.AuditRequest,
		CompanyID:      tenant.Company.Id, ActorCollection: tenant.Principal.Collection, ActorID: tenant.Principal.ActorID,
		Action: action, ResourceType: "api_key", ResourceID: keyID, OccurredAt: time.Now().UTC(),
		Payload: map[string]any{},
	})
}

var abilityTargets = []string{
	"sales", "customers", "sales-orders", "invoices", "receipts", "credit-memos",
	"purchases", "vendors", "employees", "bills", "bill-payments",
	"banking", "cheques", "deposits", "transfers", "bank-reconciliations",
	"accounting", "accounts", "journal-entries", "assets", "asset-categories",
	"inventory", "items", "stock-adjustments",
	"tax", "tax-codes", "tax-agencies", "tax-returns", "tax-return-payments",
	"settings", "payment-terms", "payment-methods",
}

func recordAbilities(rec *core.Record) ([]string, bool) {
	var scopes []string
	if err := json.Unmarshal([]byte(rec.GetString("abilities")), &scopes); err != nil {
		return nil, false
	}
	return validatedAbilities(scopes)
}

func validatedAbilities(input []string) ([]string, bool) {
	if len(input) == 1 && input[0] == "*" {
		return []string{"*"}, true
	}
	if len(input) == 0 || len(input) > 2*len(abilityTargets) {
		return nil, false
	}
	out := make([]string, 0, len(input))
	for _, scope := range input {
		target, action, _ := strings.Cut(scope, ":")
		if (action != "read" && action != "write") || !slices.Contains(abilityTargets, target) {
			return nil, false
		}
		if !slices.Contains(out, scope) {
			out = append(out, scope)
		}
	}
	return out, true
}
