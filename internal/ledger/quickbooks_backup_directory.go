package ledger

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/quickbooks/backup"
)

const (
	auditActionBackupDirectoryLinked = "quickbooks_migration.backup_directory_linked"
	backupDirectoryPreviewCommand    = "quickbooks.backup_directory_preview"
	backupDirectoryCommitCommand     = "quickbooks.backup_directory_commit"
	// The decoder shows up to 2,000 names and 2,000 classes, so one
	// selection can cover a whole list.
	backupDirectorySelectionLimit = 2000
)

type QuickBooksBackupDirectoryKey struct {
	Role string `json:"role"`
	ID   uint32 `json:"id"`
}

type QuickBooksBackupDirectoryRow struct {
	QuickBooksBackupDirectoryKey
	Name   string                        `json:"name"`
	Parent *QuickBooksBackupDirectoryKey `json:"parent,omitempty"`
	Action string                        `json:"action"`
	Reason string                        `json:"reason,omitempty"`
}

type QuickBooksBackupDirectoryReview struct {
	SourceHash     string                         `json:"source_sha256"`
	Fence          int                            `json:"fencing_token"`
	Decoder        string                         `json:"decoder"`
	Scope          string                         `json:"scope"`
	NativeStatus   string                         `json:"native_active_status"`
	Diagnostic     string                         `json:"diagnostic,omitempty"`
	DecodedTotals  map[string]int                 `json:"decoded_totals"`
	ShownTotals    map[string]int                 `json:"shown_totals"`
	Truncated      bool                           `json:"truncated"`
	SelectionLimit int                            `json:"selection_limit"`
	Rows           []QuickBooksBackupDirectoryRow `json:"rows"`
}

type QuickBooksBackupDirectoryRequest struct {
	Fence          int                            `json:"fencing_token"`
	SourceHash     string                         `json:"source_sha256"`
	Selected       []QuickBooksBackupDirectoryKey `json:"selected"`
	CreateAsActive bool                           `json:"create_as_active"`
	Approval       string                         `json:"approval,omitempty"`
	Destination    string                         `json:"destination,omitempty"`
}

type QuickBooksBackupDirectoryPlan struct {
	Destination            string                         `json:"destination"`
	Approval               string                         `json:"approval,omitempty"`
	Rows                   []QuickBooksBackupDirectoryRow `json:"rows,omitempty"`
	RequiresActiveApproval bool                           `json:"requires_active_approval,omitempty"`
	Created                int                            `json:"created"`
	Matched                int                            `json:"matched"`
}

type backupDirectorySource struct {
	QuickBooksBackupDirectoryRow
	Label          string
	nativeParentID uint32
}

type backupDirectoryDestination struct {
	ID       string `db:"id"`
	PublicID int64  `db:"public_id"`
	Name     string `db:"name"`
	Parent   string `db:"parent"`
	Active   bool   `db:"is_active"`
	Deleted  string `db:"deleted_at"`
	Customer bool   `db:"is_customer"`
	Vendor   bool   `db:"is_vendor"`
	Employee bool   `db:"is_employee"`
	Payee    bool   `db:"is_other_name"`
	Donor    bool   `db:"is_donor"`
	Member   bool   `db:"is_member"`
	Updated  string `db:"updated"`
}

type backupDirectoryMatch struct {
	backupDirectorySource
	Selected    bool
	Linked      bool
	Destination backupDirectoryDestination
}

func (s *Service) ReviewQuickBooksBackupDirectory(actor *access.Principal, companyID, runID, jobID string) (QuickBooksBackupDirectoryReview, error) {
	var review QuickBooksBackupDirectoryReview
	err := s.withQuickBooksBackupRun(actor, companyID, runID, func(tx core.App, run *core.Record) error {
		job, stage, err := loadQuickBooksBackupStage(tx, run, jobID)
		if err != nil {
			return err
		}
		review, _, err = loadBackupDirectorySource(job, stage)
		if err != nil {
			return err
		}
		review.SourceHash, review.Decoder, review.Fence = stage.SourceSHA256, stage.Decoder, run.GetInt("fencing_token")
		return nil
	})
	return review, err
}

func (s *Service) RestoreQuickBooksBackupDirectory(ctx context.Context, actor *access.Principal, companyID, runID, jobID string, req QuickBooksBackupDirectoryRequest, commit bool) (QuickBooksBackupDirectoryPlan, error) {
	var result QuickBooksBackupDirectoryPlan
	err := retryQuickBooksTransaction(ctx, func() error {
		return s.withQuickBooksBackupRun(actor, companyID, runID, func(tx core.App, run *core.Record) error {
			job, stage, err := loadQuickBooksBackupStage(tx, run, jobID)
			if err != nil {
				return err
			}
			if stage.SourceSHA256 != req.SourceHash || run.GetInt("fencing_token") != req.Fence {
				return ErrJobFenced
			}
			_, source, err := loadBackupDirectorySource(job, stage)
			if err != nil {
				return err
			}
			selection, err := selectBackupDirectory(source, req.Selected)
			if err != nil {
				return err
			}
			tenant, err := s.authorizeBackupDirectory(tx, actor, companyID, selection)
			if err != nil {
				return err
			}
			destination := tenant.Company.GetString("name")
			result = QuickBooksBackupDirectoryPlan{Destination: destination}
			actorID := tenant.Principal.ActorID
			binding, err := quickBooksBackupDigest(struct {
				Company, Destination, Run, Job, Hash, Decoder, Actor string
				Fence, Attempt                                       int
				CreateActive                                         bool
				Selection                                            []backupDirectorySource
			}{companyID, destination, runID, jobID, stage.SourceSHA256, stage.Decoder, actorID,
				req.Fence, job.GetInt("attempts"), req.CreateAsActive, selection})
			if err != nil {
				return err
			}
			if commit {
				if len(req.Approval) != 64 || req.Destination != destination {
					return fmt.Errorf("%w: approve the current preview and confirm the destination company", ErrInvalidCommand)
				}
				raw, found, err := lookupQuickBooksCommandResult(tx, companyID, actorID, backupDirectoryCommitCommand, req.Approval, binding)
				if err != nil {
					return err
				}
				if found {
					return json.Unmarshal(raw, &result)
				}
				_, found, err = lookupQuickBooksCommandResult(tx, companyID, actorID, backupDirectoryPreviewCommand, req.Approval, binding)
				if err != nil {
					return err
				}
				if !found {
					return fmt.Errorf("%w: preview this directory selection again", ErrJournalConflict)
				}
			}

			matches, err := planBackupDirectory(tx, companyID, stage.SourceSHA256, source, selection)
			if err != nil {
				return err
			}
			eligible := true
			for _, match := range matches {
				if !match.Selected {
					continue
				}
				result.Rows = append(result.Rows, match.QuickBooksBackupDirectoryRow)
				eligible = eligible && (match.Action == "create" || match.Action == "match")
				result.RequiresActiveApproval = result.RequiresActiveApproval || (match.Action == "create" && !req.CreateAsActive)
			}
			if !eligible || result.RequiresActiveApproval {
				if commit {
					return fmt.Errorf("%w: the selected directory rows cannot be restored; preview the selection again", ErrJournalConflict)
				}
				return nil
			}
			token, err := quickBooksBackupDigest(struct {
				Binding string
				Matches []backupDirectoryMatch
			}{binding, matches})
			if err != nil {
				return err
			}
			if !commit {
				result.Approval = token
				_, found, err := lookupQuickBooksCommandResult(tx, companyID, actorID, backupDirectoryPreviewCommand, token, binding)
				if err != nil || found {
					return err
				}
				return saveQuickBooksCommandResult(tx, companyID, actorID, backupDirectoryPreviewCommand, token, binding, json.RawMessage(`{}`))
			}
			if token != req.Approval {
				return fmt.Errorf("%w: the destination directory changed; preview the selection again", ErrJournalConflict)
			}
			result.Rows = nil
			if err := s.applyBackupDirectory(ctx, tx, tenant, run, stage.SourceSHA256, matches, &result); err != nil {
				return err
			}
			raw, err := json.Marshal(result)
			if err != nil {
				return err
			}
			return saveQuickBooksCommandResult(tx, companyID, actorID, backupDirectoryCommitCommand, token, binding, raw)
		})
	})
	if err != nil {
		return QuickBooksBackupDirectoryPlan{}, err
	}
	return result, nil
}

// The scanner can stage native parent IDs privately. Older inspections still
// support jobs when the decoded path establishes a unique immediate parent.
type backupDirectoryEvidence struct {
	Parents     map[uint32]uint32 `json:"staged_directory_parents,omitempty"`
	ScanLimited bool              `json:"directory_scan_limited,omitempty"`
}

func loadBackupDirectorySource(job *core.Record, stage quickBooksBackupStage) (QuickBooksBackupDirectoryReview, map[QuickBooksBackupDirectoryKey]backupDirectorySource, error) {
	review, rows := quickBooksBackupDirectorySource(stage.Directory, stage.backupDirectoryEvidence)
	return review, rows, nil
}

func quickBooksBackupDirectorySource(directory *backup.MAUIDirectoryPreview, evidence backupDirectoryEvidence) (QuickBooksBackupDirectoryReview, map[QuickBooksBackupDirectoryKey]backupDirectorySource) {
	review := QuickBooksBackupDirectoryReview{
		Scope: "decoded_names_and_relationships", NativeStatus: "unknown", SelectionLimit: backupDirectorySelectionLimit,
		DecodedTotals: map[string]int{}, ShownTotals: map[string]int{}, Rows: []QuickBooksBackupDirectoryRow{},
	}
	rows := make(map[QuickBooksBackupDirectoryKey]backupDirectorySource)
	if directory == nil {
		review.Diagnostic = "directory_unavailable"
		if evidence.ScanLimited {
			review.Diagnostic, review.Truncated = "directory_scan_limited", true
		}
		return review, rows
	}

	var decoded []backupDirectorySource
	for _, contact := range directory.Contacts {
		switch contact.Role {
		case "customer", "job", "vendor", "payee":
			key := QuickBooksBackupDirectoryKey{Role: contact.Role, ID: contact.ID}
			parentID := uint32(contact.ParentID)
			if parentID == 0 && contact.Role == "job" {
				parentID = evidence.Parents[contact.ID]
			}
			decoded = append(decoded, backupDirectorySource{
				QuickBooksBackupDirectoryRow: QuickBooksBackupDirectoryRow{QuickBooksBackupDirectoryKey: key, Name: contact.Name},
				Label:                        contact.Name, nativeParentID: parentID,
			})
		}
	}
	for _, class := range directory.Classes {
		key := QuickBooksBackupDirectoryKey{Role: "class", ID: class.ID}
		decoded = append(decoded, backupDirectorySource{
			QuickBooksBackupDirectoryRow: QuickBooksBackupDirectoryRow{QuickBooksBackupDirectoryKey: key, Name: class.Name},
			Label:                        class.Name,
		})
	}

	names := make(map[backupDirectoryName]int)
	ids := make(map[QuickBooksBackupDirectoryKey]int)
	parents := make(map[string][]backupDirectorySource)
	for _, row := range decoded {
		review.ShownTotals[row.Role]++
		ids[backupDirectoryNativeID(row.QuickBooksBackupDirectoryKey)]++
		names[backupDirectoryNameKey(row.Role, "", row.Name)]++
		if row.Role == "customer" || row.Role == "job" {
			parents[row.Name] = append(parents[row.Name], row)
		}
	}
	contactLimited, classLimited := false, false
	for _, role := range []string{"customer", "job", "vendor", "payee", "class"} {
		total, shown := directory.Totals[role], review.ShownTotals[role]
		review.DecodedTotals[role], review.ShownTotals[role] = total, shown
		if total != shown {
			if role == "class" {
				classLimited = true
			} else {
				contactLimited = true
			}
		}
	}
	review.Truncated = contactLimited || classLimited || evidence.ScanLimited
	switch {
	case evidence.ScanLimited:
		review.Diagnostic = "directory_scan_limited"
	case review.Truncated:
		review.Diagnostic = "directory_preview_truncated"
	}

	for _, row := range decoded {
		key := row.QuickBooksBackupDirectoryKey
		row.Action = "eligible"
		switch {
		case evidence.ScanLimited || (row.Role == "class" && classLimited) || (row.Role != "class" && contactLimited):
			row.Reason = "source_list_truncated"
		case row.ID == 0 || ids[backupDirectoryNativeID(key)] != 1:
			row.Reason = "ambiguous_source_id"
		case names[backupDirectoryNameKey(row.Role, "", row.Name)] != 1:
			row.Reason = "duplicate_source_name"
		case row.Role == "class" && strings.Contains(row.Name, ":"):
			row.Reason = "class_hierarchy_unsupported"
		case row.Role == "job":
			row.Parent, row.Label = backupDirectoryJobParent(row, parents)
			if row.Parent == nil {
				row.Reason = "job_parent_unverified"
			}
		}
		if row.Reason == "" && !validBackupDirectoryName(row.Role, row.Label) {
			row.Reason = "invalid_source_name"
		}
		if row.Reason != "" {
			row.Action = "ineligible"
		}
		rows[key] = row
		review.Rows = append(review.Rows, row.QuickBooksBackupDirectoryRow)
	}
	return review, rows
}

func backupDirectoryNativeID(key QuickBooksBackupDirectoryKey) QuickBooksBackupDirectoryKey {
	if key.Role != "class" {
		key.Role = "contact"
	}
	return key
}

func validBackupDirectoryName(role, name string) bool {
	if name == "" || name != strings.TrimSpace(name) || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}
	if role == "class" || role == "payee" {
		return utf8.RuneCountInString(name) <= 255
	}
	_, err := normalizeContactInput(backupDirectoryContactInput(role, name, nil))
	return err == nil
}

func backupDirectoryJobParent(job backupDirectorySource, parents map[string][]backupDirectorySource) (*QuickBooksBackupDirectoryKey, string) {
	var parent *QuickBooksBackupDirectoryKey
	var label string
	// Without a native ID a second matching prefix makes the original
	// relationship ambiguous, since a source label may contain a colon.
	for i := 1; i < len(job.Name)-1; i++ {
		if job.Name[i] != ':' {
			continue
		}
		for _, candidate := range parents[job.Name[:i]] {
			if job.nativeParentID != 0 && candidate.ID != job.nativeParentID {
				continue
			}
			if parent != nil {
				return nil, ""
			}
			key := candidate.QuickBooksBackupDirectoryKey
			parent, label = &key, job.Name[i+1:]
		}
	}
	return parent, label
}

func selectBackupDirectory(source map[QuickBooksBackupDirectoryKey]backupDirectorySource, keys []QuickBooksBackupDirectoryKey) ([]backupDirectorySource, error) {
	if len(keys) == 0 || len(keys) > backupDirectorySelectionLimit {
		return nil, fmt.Errorf("%w: select between 1 and %d decoded directory rows", ErrInvalidCommand, backupDirectorySelectionLimit)
	}
	selection := make([]backupDirectorySource, 0, len(keys))
	seen := make(map[QuickBooksBackupDirectoryKey]bool, len(keys))
	for _, key := range keys {
		row, ok := source[key]
		if !ok || seen[key] {
			return nil, fmt.Errorf("%w: selection includes duplicate or unknown directory IDs", ErrInvalidCommand)
		}
		seen[key] = true
		selection = append(selection, row)
	}
	slices.SortFunc(selection, func(a, b backupDirectorySource) int {
		if byRole := strings.Compare(a.Role, b.Role); byRole != 0 {
			return byRole
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return selection, nil
}

func (s *Service) authorizeBackupDirectory(tx core.App, actor *access.Principal, companyID string, selection []backupDirectorySource) (*access.AuthorizedTenant, error) {
	opts := wizardAuthOptions
	opts.AllowIncompleteSetup = false
	tenant, err := s.authorizer.AuthorizeInTx(tx, actor, companyID, opts)
	if err != nil {
		return nil, err
	}
	checked := map[string]bool{}
	for _, row := range selection {
		role := row.Role
		if role == "job" {
			role = "customer"
		}
		if checked[role] {
			continue
		}
		checked[role] = true
		switch role {
		case "customer", "vendor":
			err = authorizeContactRoles(s.authorizer, tx, actor, companyID, role == "customer", role == "vendor", false)
		case "payee":
			_, err = s.authorizer.AuthorizeInTx(tx, actor, companyID, otherNameAuthOptions)
		case "class":
			_, err = s.authorizer.AuthorizeInTx(tx, actor, companyID, access.CompanyAuthOptions{
				AllowedAudiences: []access.ActorKind{access.ActorStaff}, AllSections: []auth.Section{auth.SectionLists},
			})
		}
		if err != nil {
			return nil, err
		}
	}
	return tenant, nil
}

type backupDirectoryName struct {
	Class  bool
	Parent string
	Name   string
}

func backupDirectoryNameKey(role, parent, name string) backupDirectoryName {
	// Match Unicode case folding consistently for source and destination, even
	// when SQLite's built-in case-insensitive collation only handles ASCII.
	name = strings.Map(func(r rune) rune {
		folded := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			folded = min(folded, next)
		}
		return folded
	}, strings.TrimSpace(name))
	return backupDirectoryName{Class: role == "class", Parent: parent, Name: name}
}

type backupDirectoryLink struct {
	Role     string `db:"role"`
	SourceID uint32 `db:"source_id"`
	RecordID string `db:"record_id"`
}

type backupDirectoryPlanner struct {
	source       map[QuickBooksBackupDirectoryKey]backupDirectorySource
	selected     map[QuickBooksBackupDirectoryKey]bool
	destinations map[backupDirectoryName][]backupDirectoryDestination
	links        map[QuickBooksBackupDirectoryKey][]backupDirectoryLink
	linkCounts   map[string]int
	planned      map[QuickBooksBackupDirectoryKey]backupDirectoryMatch
	matches      []backupDirectoryMatch
}

func planBackupDirectory(tx core.App, companyID, sourceHash string, source map[QuickBooksBackupDirectoryKey]backupDirectorySource,
	selection []backupDirectorySource) ([]backupDirectoryMatch, error) {
	planner := backupDirectoryPlanner{
		source: source, selected: make(map[QuickBooksBackupDirectoryKey]bool),
		destinations: make(map[backupDirectoryName][]backupDirectoryDestination),
		links:        make(map[QuickBooksBackupDirectoryKey][]backupDirectoryLink), linkCounts: make(map[string]int),
		planned: make(map[QuickBooksBackupDirectoryKey]backupDirectoryMatch),
	}
	loadContacts, loadClasses := false, false
	for _, row := range selection {
		planner.selected[row.QuickBooksBackupDirectoryKey] = true
		loadContacts = loadContacts || row.Role != "class"
		loadClasses = loadClasses || row.Role == "class"
	}
	params := dbx.Params{"company": companyID}
	if loadContacts {
		var contacts []backupDirectoryDestination
		err := tx.DB().NewQuery(`
			SELECT id, public_id, display_name AS name, parent, is_active, deleted_at, updated,
			       is_customer, is_vendor, is_employee, is_other_name, is_donor, is_member
			FROM contacts WHERE company = {:company}
		`).Bind(params).All(&contacts)
		if err != nil {
			return nil, err
		}
		for _, contact := range contacts {
			key := backupDirectoryNameKey("contact", contact.Parent, contact.Name)
			planner.destinations[key] = append(planner.destinations[key], contact)
		}
	}
	if loadClasses {
		var classes []backupDirectoryDestination
		err := tx.DB().NewQuery(`
			SELECT id, public_id, name, is_active, updated
			FROM classifications WHERE company = {:company}
		`).Bind(params).All(&classes)
		if err != nil {
			return nil, err
		}
		for _, class := range classes {
			key := backupDirectoryNameKey("class", "", class.Name)
			planner.destinations[key] = append(planner.destinations[key], class)
		}
	}

	var links []backupDirectoryLink
	err := tx.DB().NewQuery(`
		SELECT json_extract(payload, '$.role') AS role, json_extract(payload, '$.source_id') AS source_id,
		       resource_id AS record_id
		FROM ` + audit.CollectionAuditRows + `
		WHERE company = {:company} AND action = {:action} AND json_extract(payload, '$.sha256') = {:hash}
	`).Bind(dbx.Params{"company": companyID, "action": auditActionBackupDirectoryLinked, "hash": sourceHash}).All(&links)
	if err != nil {
		return nil, err
	}
	for _, link := range links {
		key := backupDirectoryNativeID(QuickBooksBackupDirectoryKey{Role: link.Role, ID: link.SourceID})
		planner.links[key] = append(planner.links[key], link)
		planner.linkCounts[backupDirectoryLinkKey(link.Role, link.RecordID)]++
	}
	for _, row := range selection {
		planner.plan(row)
	}
	return planner.matches, nil
}

func backupDirectoryLinkKey(role, recordID string) string {
	if role == "class" {
		return "class:" + recordID
	}
	return "contact:" + recordID
}

// The decoded parent path is a strict prefix of the job path, so planning
// dependencies first always terminates and supplies creation order.
func (p *backupDirectoryPlanner) plan(row backupDirectorySource) backupDirectoryMatch {
	key := row.QuickBooksBackupDirectoryKey
	if planned, ok := p.planned[key]; ok {
		return planned
	}
	match := backupDirectoryMatch{backupDirectorySource: row, Selected: p.selected[key]}
	if match.Action == "eligible" {
		p.planEligible(&match)
	}
	p.planned[key] = match
	p.matches = append(p.matches, match)
	return match
}

func (p *backupDirectoryPlanner) planEligible(match *backupDirectoryMatch) {
	var parentID string
	link := p.links[backupDirectoryNativeID(match.QuickBooksBackupDirectoryKey)]
	if match.Parent != nil {
		parent := p.plan(p.source[*match.Parent])
		if !(parent.Selected && (parent.Action == "match" || parent.Action == "create") ||
			parent.Linked && parent.Action == "match") {
			match.Action, match.Reason = "ineligible", "job_parent_not_restored_or_selected"
			return
		}
		if parent.Action == "create" {
			// No destination record can reference a parent that does not exist.
			if len(link) != 0 {
				match.Action, match.Reason = "conflict", "source_link_changed"
				return
			}
			match.Action = "create"
			return
		}
		parentID = parent.Destination.ID
	}

	destinations := p.destinations[backupDirectoryNameKey(match.Role, parentID, match.Label)]
	switch {
	case len(destinations) > 1:
		match.Action, match.Reason = "conflict", "duplicate_destination_name"
	case len(link) > 1 || (len(link) == 1 && (link[0].Role != match.Role || len(destinations) == 0 || destinations[0].ID != link[0].RecordID)):
		match.Action, match.Reason = "conflict", "source_link_changed"
	case len(destinations) == 0:
		match.Action = "create"
	default:
		destination := destinations[0]
		match.Destination = destination
		match.Linked = len(link) == 1
		switch {
		case p.linkCounts[backupDirectoryLinkKey(match.Role, destination.ID)] > len(link):
			match.Action, match.Reason = "conflict", "destination_already_linked"
		case destination.Deleted != "" || !destination.Active:
			match.Action, match.Reason = "conflict", "destination_inactive_or_deleted"
		case !backupDirectoryRolesMatch(match.Role, destination):
			match.Action, match.Reason = "conflict", "incompatible_destination_role"
		case destination.Name != match.Label:
			match.Action, match.Reason = "conflict", "destination_name_differs"
		default:
			match.Action = "match"
		}
	}
}

func backupDirectoryRolesMatch(role string, destination backupDirectoryDestination) bool {
	if role == "class" {
		return true
	}
	return !destination.Employee && !destination.Donor && !destination.Member &&
		destination.Customer == (role == "customer" || role == "job") &&
		destination.Vendor == (role == "vendor") &&
		destination.Payee == (role == "payee")
}

func backupDirectoryContactInput(role, name string, parent *int64) ContactInput {
	return ContactInput{
		DisplayName: name, ParentID: parent, Active: true,
		IsCustomer: role == "customer" || role == "job", IsVendor: role == "vendor",
	}
}

func (s *Service) applyBackupDirectory(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, run *core.Record,
	sourceHash string, matches []backupDirectoryMatch, result *QuickBooksBackupDirectoryPlan) error {
	now := time.Now().UTC()
	publicIDs := make(map[QuickBooksBackupDirectoryKey]int64)
	for _, match := range matches {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		dest := match.Destination
		if match.Selected {
			if match.Action == "create" {
				var parent *int64
				if match.Parent != nil {
					id := publicIDs[*match.Parent]
					if id == 0 {
						return fmt.Errorf("%w: the approved job parent is missing", ErrJournalConflict)
					}
					parent = &id
				}
				var err error
				dest, err = s.createBackupDirectoryRow(ctx, tx, tenant, match, parent, now)
				if err != nil {
					return err
				}
				result.Created++
			} else {
				result.Matched++
			}
			if !match.Linked {
				if err := linkBackupDirectoryRow(tx, tenant, match, dest.ID, sourceHash, now); err != nil {
					return err
				}
			}
		}
		publicIDs[match.QuickBooksBackupDirectoryKey] = dest.PublicID
	}
	results := decodeStepResults(run)
	results["backup_directory"] = map[string]any{
		"committed_at": now.Format(time.RFC3339), "file_sha256": sourceHash, "source": "qbb",
		"created": result.Created, "matched": result.Matched,
	}
	run.Set("step_results", results)
	// The Customers and Vendors steps count as done once names of their kind
	// are restored or matched from the backup.
	steps := map[string]bool{}
	for _, match := range matches {
		if !match.Selected {
			continue
		}
		switch match.Role {
		case "customer", "job":
			steps["customers"] = true
		case "vendor", "payee":
			steps["vendors"] = true
		}
	}
	for step := range steps {
		markQuickBooksStepDone(run, step, map[string]any{"source": "qbb", "file_sha256": sourceHash})
	}
	run.Set("revision", run.GetInt("revision")+1)
	return tx.Save(run)
}

func linkBackupDirectoryRow(tx core.App, tenant *access.AuthorizedTenant, row backupDirectoryMatch,
	recordID, sourceHash string, now time.Time) error {
	resourceType := "contact"
	if row.Role == "class" {
		resourceType = "classification"
	}
	actorCollection := tenant.Principal.Collection
	if actorCollection == "" {
		actorCollection = string(tenant.Principal.Kind)
	}
	var parentID uint32
	if row.Parent != nil {
		parentID = row.Parent.ID
	}
	return audit.Append(tx, audit.Event{
		RequestDetails: tenant.Principal.AuditRequest, CompanyID: tenant.Company.Id,
		ActorCollection: actorCollection, ActorID: tenant.Principal.ActorID,
		Action: auditActionBackupDirectoryLinked, ResourceType: resourceType, ResourceID: recordID, OccurredAt: now,
		Payload: map[string]any{
			"sha256": sourceHash, "role": row.Role, "source_id": row.ID, "source_parent_id": parentID, "action": row.Action,
		},
	})
}

func (s *Service) createBackupDirectoryRow(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, row backupDirectoryMatch,
	parent *int64, now time.Time) (backupDirectoryDestination, error) {
	switch row.Role {
	case "class":
		return createBackupDirectoryClass(tx, tenant, row.Label, now)
	case "payee":
		// PocketBase joins nested transactions when the service uses tx.
		service := *s
		service.app = tx
		active := true
		out, err := service.SaveOtherName(ctx, tenant.Principal, tenant.Company.Id, OtherNameInput{DisplayName: row.Label, Active: &active})
		return backupDirectoryDestination{ID: out.RecordID, PublicID: out.ID}, err
	default:
		out, err := s.saveContactInTx(tx, tenant.Principal, tenant.Company.Id, backupDirectoryContactInput(row.Role, row.Label, parent))
		if err != nil {
			return backupDirectoryDestination{}, err
		}
		rec, err := findCompanyContact(tx, tenant.Company.Id, out.ID, true)
		if err != nil {
			return backupDirectoryDestination{}, err
		}
		if rec == nil {
			return backupDirectoryDestination{}, fmt.Errorf("%w: the restored contact is missing", ErrJournalConflict)
		}
		return backupDirectoryDestination{ID: rec.Id, PublicID: out.ID}, nil
	}
}

func createBackupDirectoryClass(tx core.App, tenant *access.AuthorizedTenant, name string, now time.Time) (backupDirectoryDestination, error) {
	// The reference-list endpoint owns its HTTP validation. Use the same
	// classifications schema, name limit, sequence, and creation audit here.
	col, err := tx.FindCollectionByNameOrId(CollectionClassifications)
	if err != nil {
		return backupDirectoryDestination{}, err
	}
	publicID, err := NextSequence(tx, CollectionClassifications+".public_id")
	if err != nil {
		return backupDirectoryDestination{}, err
	}
	rec := core.NewRecord(col)
	rec.Set("company", tenant.Company.Id)
	rec.Set("public_id", publicID)
	rec.Set("name", name)
	rec.Set("is_active", true)
	if err := tx.Save(rec); err != nil {
		return backupDirectoryDestination{}, err
	}
	actorCollection := tenant.Principal.Collection
	if actorCollection == "" {
		actorCollection = string(tenant.Principal.Kind)
	}
	err = audit.Append(tx, audit.Event{
		RequestDetails: tenant.Principal.AuditRequest, CompanyID: tenant.Company.Id,
		ActorCollection: actorCollection, ActorID: tenant.Principal.ActorID,
		Action: "classification.created", ResourceType: "classification", ResourceID: rec.Id, OccurredAt: now,
		Payload: map[string]any{"public_id": publicID, "after": map[string]any{
			"id": publicID, "record_id": rec.Id, "name": name, "is_active": true,
		}},
	})
	return backupDirectoryDestination{ID: rec.Id, PublicID: publicID}, err
}
