package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/companies"
	"github.com/compdani/lineledger/internal/ledger"
)

const proposalsCollection = "mcp_write_proposals"

type authenticateKey struct{}
type authenticateFunc func(core.App) (*access.AuthorizedTenant, string, error)
type actionError struct{ message string }

func (e *actionError) Error() string { return e.message }

var errProposalMissing = &actionError{"No proposal was found for that token and credential in this organization. Propose the write again to get a fresh token."}

type action struct {
	kind, name, title, ability string
	section                    auth.Section
	fields                     []field
}

var actions = []action{
	{"invoice", "propose-invoice", "Propose Invoice", "invoices:write", auth.SectionCustomers, []field{
		{"customer", "string", "Customer name."}, {"contact_id", "integer", "Customer API ID."},
		{"invoice_date", "string", "Invoice date (YYYY-MM-DD)."}, {"due_date", "string", "Optional due date."},
		{"customer_message", "string", "Optional customer message."},
		{"lines", "array", "Invoice lines with account or account_id, description, quantity, unit_price or unit_price_cents, and optional tax_code_id."},
	}},
	{"bill", "propose-bill", "Propose Bill", "bills:write", auth.SectionVendors, []field{
		{"vendor", "string", "Vendor name."}, {"contact_id", "integer", "Vendor API ID."},
		{"bill_date", "string", "Bill date (YYYY-MM-DD)."}, {"due_date", "string", "Optional due date."},
		{"vendor_reference", "string", "Optional vendor reference."},
		{"lines", "array", "Bill lines with account or account_id, description, quantity, unit_price or unit_price_cents, and optional tax_code_id."},
	}},
	{"expense", "propose-expense", "Propose Expense", "journal-entries:write", auth.SectionAccounting, []field{
		{"date", "string", "Expense date (YYYY-MM-DD)."}, {"expense_account", "string", "Expense account name or code."},
		{"expense_account_id", "integer", "Expense account API ID."}, {"paid_from", "string", "Payment account name or code."},
		{"paid_from_account_id", "integer", "Payment account API ID."}, {"amount", "number", "Amount in dollars."},
		{"amount_cents", "integer", "Amount in cents."},
	}},
	{"journal_entry", "propose-journal-entry", "Propose Journal Entry", "journal-entries:write", auth.SectionAccounting, []field{
		{"entry_date", "string", "Journal entry date (YYYY-MM-DD)."},
		{"lines", "array", "Balanced journal lines with account or account_id, debit or debit_cents, credit or credit_cents, and optional memo."},
	}},
}

type proposalPayload struct {
	Kind            string                      `json:"kind"`
	Date            string                      `json:"date"`
	Memo            string                      `json:"memo,omitempty"`
	Post            bool                        `json:"post"`
	ContactID       int64                       `json:"contact_id,omitempty"`
	DueDate         string                      `json:"due_date,omitempty"`
	VendorReference string                      `json:"vendor_reference,omitempty"`
	CustomerMessage string                      `json:"customer_message,omitempty"`
	Document        []ledger.DocumentLineInput  `json:"document,omitempty"`
	Journal         []ledger.V1JournalLineInput `json:"journal,omitempty"`
}

func actionServer(policy *access.Access) server {
	s := server{
		name: "LineLedger Business Actions", policy: policy,
		instructions: "Show the proposal preview to the user and wait for explicit approval before confirming a change. Amounts are in dollars unless a cents field is specified.",
	}
	for _, spec := range actions {
		fields := append(slices.Clone(spec.fields), field{"memo", "string", "An optional memo."}, field{"post", "boolean", "Post on confirmation. Defaults to true."})
		entry := readTool(spec.name, spec.title, "Validate a proposed write and return a preview and confirmation token.", spec.ability,
			s.propose(spec), fields...)
		entry.sections = []auth.Section{spec.section}
		addWriteLineSchema(entry, spec)
		s.tools = append(s.tools, entry)
	}
	confirm := readTool("confirm-proposal", "Confirm Proposal", "Commit a proposal using its confirmation token after the user approves the preview.", "", s.confirm,
		field{"token", "string", "The token returned by the propose tool."})
	confirm.abilities = nil
	s.tools = append(s.tools, confirm)
	return s
}

func addWriteLineSchema(entry tool, spec action) {
	if spec.kind == "expense" {
		return
	}
	p := entry.InputSchema.(map[string]any)["properties"].(map[string]any)
	properties := map[string]any{
		"account":    map[string]string{"type": "string"},
		"account_id": map[string]string{"type": "integer"},
	}
	if spec.kind == "journal_entry" {
		properties["memo"] = map[string]string{"type": "string"}
		for _, key := range []string{"debit", "credit"} {
			properties[key] = map[string]string{"type": "number"}
			properties[key+"_cents"] = map[string]string{"type": "integer"}
		}
	} else {
		properties["description"] = map[string]string{"type": "string"}
		properties["quantity"] = map[string]string{"type": "number"}
		properties["unit_price"] = map[string]string{"type": "number"}
		properties["unit_price_cents"] = map[string]string{"type": "integer"}
		properties["tax_code_id"] = map[string]string{"type": "integer"}
	}
	old := p["lines"].(map[string]string)
	p["lines"] = map[string]any{
		"type": "array", "description": old["description"],
		"items": map[string]any{"type": "object", "properties": properties},
	}
}

func (s server) propose(spec action) toolHandler {
	return func(ctx context.Context, app core.App, _ *access.AuthorizedTenant, args arguments) (string, error) {
		var out string
		err := app.RunInTransaction(func(tx core.App) error {
			tenant, credential, err := s.writeTenant(ctx, tx)
			if err != nil {
				return err
			}
			if !s.allowed(tx, tenant, []string{spec.ability}, []auth.Section{spec.section}) {
				return &actionError{"This credential does not have permission to propose this write."}
			}
			payload, err := prepareProposal(tx, tenant, spec.kind, args)
			if err != nil {
				return err
			}
			preview, err := previewProposal(tx, tenant, spec, payload)
			if err != nil {
				return err
			}
			displayPreview := preview
			if lock := tenant.Company.GetString("lock_date"); lock != "" && payload.Date <= lock {
				displayPreview += fmt.Sprintf("\nWARNING: %s is on or before the books lock date (%s). Confirming will be rejected.", payload.Date, lock)
			}
			canonical, err := json.Marshal(payload)
			if err != nil {
				return err
			}
			token := base64.RawURLEncoding.EncodeToString(randBytes())
			col, err := tx.FindCollectionByNameOrId(proposalsCollection)
			if err != nil {
				return err
			}
			now := time.Now().UTC()
			expiry := now.Add(24 * time.Hour)
			rec := core.NewRecord(col)
			rec.Set("company", tenant.Company.Id)
			rec.Set("actor", actorBinding(tenant))
			rec.Set("credential", credential)
			rec.Set("token_hash", digest(token))
			rec.Set("payload", string(canonical))
			rec.Set("payload_hash", digest(string(canonical)))
			rec.Set("preview", preview)
			rec.Set("expires_at", expiry)
			if err := tx.Save(rec); err != nil {
				return err
			}
			if err := auditProposal(tx, tenant, rec.Id, "mcp.proposal_created", payload.Kind, now); err != nil {
				return err
			}
			out = displayPreview + "\n\nNothing has been written yet. This is a proposal only.\nTo commit it, call the confirm-proposal tool with token: " + token + "\nThe proposal expires at " + expiry.Format(time.RFC3339) + "."
			return nil
		})
		return out, err
	}
}

func randBytes() []byte {
	var value [32]byte
	_, _ = rand.Read(value[:])
	return value[:]
}

func (s server) authenticatedTenant(ctx context.Context, app core.App) (*access.AuthorizedTenant, string, error) {
	authenticate, ok := ctx.Value(authenticateKey{}).(authenticateFunc)
	if !ok {
		return nil, "", access.ErrUnauthenticated
	}
	tenant, credential, err := authenticate(app)
	if err != nil || credential == "" {
		return nil, "", access.ErrUnauthenticated
	}
	return tenant, credential, nil
}

func (s server) writeTenant(ctx context.Context, app core.App) (*access.AuthorizedTenant, string, error) {
	tenant, credential, err := s.authenticatedTenant(ctx, app)
	if err != nil {
		return nil, "", err
	}
	if !companies.MCPWritesOperatorEnabled() {
		return nil, "", &actionError{"Agentic writes are disabled on this server. An operator must enable them (MCP_WRITE_ENABLED)."}
	}
	if !companies.CompanyMCPWritesEnabled(tenant.Company) {
		return nil, "", &actionError{"This organization has not enabled agentic writes. Turn them on in the LineLedger settings first."}
	}
	return tenant, credential, nil
}

func actorBinding(tenant *access.AuthorizedTenant) string {
	return string(tenant.Principal.Kind) + ":" + tenant.Principal.ActorID
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func auditProposal(tx core.App, tenant *access.AuthorizedTenant, id, event, kind string, now time.Time) error {
	collection := tenant.Principal.Collection
	if tenant.Principal.Kind == access.ActorAPIKey {
		collection = "company_api_keys"
	}
	return audit.Append(tx, audit.Event{
		RequestDetails: tenant.Principal.AuditRequest,
		CompanyID:      tenant.Company.Id, ActorCollection: collection, ActorID: tenant.Principal.ActorID,
		Action: event, ResourceType: "mcp_write_proposal", ResourceID: id, OccurredAt: now,
		Payload: map[string]any{"tool": kind},
	})
}

func (s server) confirm(ctx context.Context, app core.App, _ *access.AuthorizedTenant, args arguments) (string, error) {
	var out string
	err := app.RunInTransaction(func(tx core.App) error {
		tenant, credential, err := s.authenticatedTenant(ctx, tx)
		if err != nil {
			return err
		}
		token := args.text("token")
		if raw, err := base64.RawURLEncoding.Strict().DecodeString(token); err != nil || len(raw) != 32 {
			return errProposalMissing
		}
		rec, err := tx.FindFirstRecordByFilter(proposalsCollection,
			"company = {:company} && token_hash = {:hash} && actor = {:actor} && credential = {:credential}",
			dbx.Params{"company": tenant.Company.Id, "hash": digest(token), "actor": actorBinding(tenant), "credential": credential})
		if err != nil {
			return errProposalMissing
		}
		canonical := rec.GetString("payload")
		if subtle.ConstantTimeCompare([]byte(digest(canonical)), []byte(rec.GetString("payload_hash"))) != 1 {
			return errProposalMissing
		}
		// Repeating a confirmed token is always a clean no-op, before expiry,
		// opt-in and ability checks, exactly like Laravel's ConfirmProposalTool.
		if result := rec.GetString("result"); result != "" {
			out = result
			return nil
		}
		var payload proposalPayload
		if json.Unmarshal([]byte(canonical), &payload) != nil {
			return errProposalMissing
		}
		index := slices.IndexFunc(actions, func(a action) bool { return a.kind == payload.Kind })
		if index < 0 {
			return errProposalMissing
		}
		spec := actions[index]
		if !companies.MCPWritesOperatorEnabled() {
			return &actionError{"Agentic writes are disabled on this server. An operator must enable them (MCP_WRITE_ENABLED)."}
		}
		if !companies.CompanyMCPWritesEnabled(tenant.Company) {
			return &actionError{"This organization has not enabled agentic writes. Turn them on in the LineLedger settings first."}
		}
		if !s.allowed(tx, tenant, []string{spec.ability}, []auth.Section{spec.section}) {
			return &actionError{"This credential does not have permission to confirm this write."}
		}
		now := time.Now().UTC()
		if !rec.GetDateTime("expires_at").Time().After(now) {
			return &actionError{"This proposal has expired. Propose the write again to get a fresh token."}
		}
		preview, err := previewProposal(tx, tenant, spec, payload)
		if err != nil {
			return err
		}
		// A change to any referenced account, contact, tax rate or amounts that
		// changes the preview requires fresh approval.
		if preview != rec.GetString("preview") {
			return &actionError{"The books changed since this proposal was created. Propose the write again to review it."}
		}
		accounts, taxes := payload.references()
		if err := ledger.CheckMCPWriteLocks(tx, tenant, payload.Date, accounts, taxes); err != nil {
			return actionLedgerError(err)
		}
		result, err := commitProposal(ctx, tx, s.policy, tenant, payload)
		if err != nil {
			return actionLedgerError(err)
		}
		out = "Confirmed.\n\n" + rec.GetString("preview") + "\n\n" + result
		rec.Set("result", out)
		rec.Set("confirmed_at", now)
		if err := tx.Save(rec); err != nil {
			return err
		}
		return auditProposal(tx, tenant, rec.Id, "mcp.proposal_confirmed", payload.Kind, now)
	})
	return out, err
}

func actionLedgerError(err error) error {
	switch {
	case errors.Is(err, ledger.ErrPeriodLocked):
		return &actionError{"The books are locked for that date. Nothing was written."}
	case errors.Is(err, ledger.ErrTaxPeriodFiled):
		return &actionError{"A filed sales-tax return locks that date. Nothing was written."}
	case errors.Is(err, ledger.ErrUnbalanced):
		return &actionError{"The entry did not balance. Nothing was written."}
	case errors.Is(err, ledger.ErrMissingExchangeRate):
		return &actionError{"No exchange rate is available for the document date. Nothing was written."}
	default:
		return &actionError{"The proposal could not be validated or committed. Nothing was written."}
	}
}
