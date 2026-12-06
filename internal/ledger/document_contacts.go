package ledger

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// documentContactRole is the directory flag a document's inline "type a new
// name" picker mints, mirroring Laravel's Contact::create calls in the form
// components (customer/vendor) and ManagesPayeeCombo (other name).
type documentContactRole int

const (
	documentContactCustomer documentContactRole = iota
	documentContactVendor
	documentContactOtherName
)

func (r documentContactRole) field() string {
	switch r {
	case documentContactCustomer:
		return "is_customer"
	case documentContactVendor:
		return "is_vendor"
	default:
		return "is_other_name"
	}
}

func (r documentContactRole) label() string {
	switch r {
	case documentContactCustomer:
		return "customer"
	case documentContactVendor:
		return "vendor"
	default:
		return "payee"
	}
}

func validateDocumentContactPicker(tenant *access.AuthorizedTenant, name string, selectedID int64, role documentContactRole) error {
	if tenant == nil || !tenant.Principal.IsStaff() {
		return access.ErrAudienceForbidden
	}
	if selectedID != 0 {
		return fmt.Errorf("%w: choose an existing %s or enter a new name", ErrInvalidDocument, role.label())
	}
	if name == "" {
		return fmt.Errorf("%w: enter a new %s name", ErrInvalidDocument, role.label())
	}
	if utf8.RuneCountInString(name) > maxContactNameRunes || strings.ContainsAny(name, "\r\n\x00") {
		return fmt.Errorf("%w: the new %s name must be at most %d characters", ErrInvalidDocument, role.label(), maxContactNameRunes)
	}
	return nil
}

// createDocumentContactInTx inserts the contact and its audit row in the document transaction.
func createDocumentContactInTx(txApp core.App, tenant *access.AuthorizedTenant, actor *access.Principal,
	name string, selectedID int64, role documentContactRole,
) (*core.Record, error) {
	name = strings.TrimSpace(name)
	if err := validateDocumentContactPicker(tenant, name, selectedID, role); err != nil {
		return nil, err
	}

	publicID, err := NextSequence(txApp, contactPublicIDScope)
	if err != nil {
		return nil, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionContacts)
	if err != nil {
		return nil, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("display_name", name)
	rec.Set("is_active", true)
	rec.Set(role.field(), true)
	if err := txApp.Save(rec); err != nil {
		return nil, fmt.Errorf("create %s: %w", role.label(), err)
	}
	if err := writeContactAuditRow(txApp, tenant.Company.Id, actor, time.Now().UTC(), auditActionContactCreated, rec.Id,
		map[string]any{"contact": snapshotContact(rec), "attributes": AuditModelAttributes(rec)}); err != nil {
		return nil, err
	}
	return rec, nil
}

// documentContactRoleForControlAccount maps an AR/AP control account to the
// directory role a line's inline picker mints, matching
// ManagesLineContacts::lineContactRole().
func documentContactRoleForControlAccount(account *core.Record) *documentContactRole {
	if account == nil {
		return nil
	}
	role := documentContactCustomer
	switch account.GetString("subtype") {
	case "accounts_receivable":
		role = documentContactCustomer
	case "accounts_payable":
		role = documentContactVendor
	default:
		return nil
	}
	return &role
}

func newDocumentLineContactRole(app core.App, tenant *access.AuthorizedTenant, accountID, selectedID int64, name string) (*documentContactRole, error) {
	if strings.TrimSpace(name) == "" {
		return nil, nil
	}
	if !tenant.Principal.IsStaff() {
		return nil, access.ErrAudienceForbidden
	}
	if selectedID != 0 {
		return nil, fmt.Errorf("%w: choose a line contact or enter a new name", ErrInvalidDocument)
	}
	account, err := findCompanyAccount(app, tenant.Company.Id, accountID)
	if err != nil {
		return nil, err
	}
	role := documentContactRoleForControlAccount(account)
	if role == nil {
		return nil, fmt.Errorf("%w: only receivable and payable lines can create contacts", ErrInvalidDocument)
	}
	return role, nil
}

// CreateDocumentContactInTx is the web-layer entry point for a form's
// type-to-create picker when the document save lives in the web package.
func CreateDocumentContactInTx(txApp core.App, tenant *access.AuthorizedTenant, actor *access.Principal,
	name string, selectedID int64, role string,
) (*core.Record, error) {
	switch role {
	case "customer":
		return createDocumentContactInTx(txApp, tenant, actor, name, selectedID, documentContactCustomer)
	case "vendor":
		return createDocumentContactInTx(txApp, tenant, actor, name, selectedID, documentContactVendor)
	case "payee":
		return createDocumentPayeeInTx(txApp, tenant, actor, name, selectedID)
	default:
		return nil, fmt.Errorf("%w: unknown contact role", ErrInvalidDocument)
	}
}

// createDocumentPayeeInTx is the cheque/expense payee rule: Laravel's payee
// combo first reuses an exact-name payable contact of any role, otherwise mints
// an Other name (is_other_name), never a duplicate.
func createDocumentPayeeInTx(txApp core.App, tenant *access.AuthorizedTenant, actor *access.Principal, name string, selectedID int64) (*core.Record, error) {
	name = strings.TrimSpace(name)
	if err := validateDocumentContactPicker(tenant, name, selectedID, documentContactOtherName); err != nil {
		return nil, err
	}
	matches, err := txApp.FindRecordsByFilter(CollectionContacts,
		"company = {:company} && is_active = true && deleted_at = '' && (is_vendor = true || is_customer = true || is_employee = true || is_other_name = true)",
		"public_id", 0, 0, map[string]any{"company": tenant.Company.Id})
	if err != nil {
		return nil, err
	}
	for _, match := range matches {
		if strings.EqualFold(match.GetString("display_name"), name) {
			return match, nil
		}
	}
	return createDocumentContactInTx(txApp, tenant, actor, name, 0, documentContactOtherName)
}
