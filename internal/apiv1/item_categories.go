package apiv1

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

const (
	collectionItemCategories  = "item_categories"
	itemCategorySequenceScope = "item_categories.public_id"
)

type itemCategoryInput struct {
	Name     string `json:"name"`
	ParentID *int64 `json:"parent_id"`
	IsActive *bool  `json:"is_active"`
}

type itemCategoryResource struct {
	ID         int64  `json:"id"`
	RecordID   string `json:"record_id"`
	Name       string `json:"name"`
	ParentID   int64  `json:"parent_id"`
	ParentName string `json:"parent_name"`
	IsActive   bool   `json:"is_active"`
}

func projectItemCategory(app core.App, companyID string, rec *core.Record) itemCategoryResource {
	row := itemCategoryResource{
		ID:       rec.GetInt64("public_id"),
		RecordID: rec.Id,
		Name:     rec.GetString("name"),
		IsActive: rec.GetBool("is_active"),
	}
	if parentID := strings.TrimSpace(rec.GetString("parent")); parentID != "" {
		parent, err := app.FindRecordById(collectionItemCategories, parentID)
		if err == nil && parent.GetString("company") == companyID {
			row.ParentID = parent.GetInt64("public_id")
			row.ParentName = parent.GetString("name")
		}
	}
	return row
}

func itemCategoryID(raw string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents {
		return 0, access.ErrCrossTenantRecord
	}
	return id, nil
}

func itemCategoryRecord(app core.App, companyID string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(collectionItemCategories,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

func persistItemCategory(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, existing *core.Record) (int, any, error) {
	status := http.StatusCreated
	if existing != nil {
		status = http.StatusOK
	}
	var body itemCategoryInput
	if err := decodeBody(e, &body, false); err != nil {
		return 0, nil, invalidField("body", "Submit one valid JSON object.")
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		return 0, nil, invalidField("name", "The name field is required.")
	}
	if utf8.RuneCountInString(name) > 255 {
		return 0, nil, invalidField("name", "The name field must not be greater than 255 characters.")
	}

	exclude := ""
	if existing != nil {
		exclude = existing.Id
	}
	parentRecordID, err := resolveItemCategoryParent(app, tenant.Company.Id, body.ParentID, exclude)
	if err != nil {
		return 0, nil, err
	}
	if existing != nil && body.ParentID != nil && *body.ParentID != 0 {
		cycle, err := itemCategoryDescendsFrom(app, tenant.Company.Id, parentRecordID, existing.Id)
		if err != nil {
			return 0, nil, err
		}
		if cycle {
			return 0, nil, invalidField("parent_id", "A category cannot be nested under one of its own sub-categories.")
		}
	}

	rec := existing
	if rec == nil {
		publicID, err := ledger.NextSequence(app, itemCategorySequenceScope)
		if err != nil {
			return 0, nil, err
		}
		col, err := app.FindCollectionByNameOrId(collectionItemCategories)
		if err != nil {
			return 0, nil, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", publicID)
		rec.Set("company", tenant.Company.Id)
	}
	rec.Set("name", name)
	if parentRecordID == "" {
		rec.Set("parent", nil)
	} else {
		rec.Set("parent", parentRecordID)
	}
	if existing == nil {
		rec.Set("is_active", body.IsActive == nil || *body.IsActive)
	} else if body.IsActive != nil {
		rec.Set("is_active", *body.IsActive)
	}
	if err := app.Save(rec); err != nil {
		return 0, nil, err
	}
	return status, envelope{Data: projectItemCategory(app, tenant.Company.Id, rec)}, nil
}

func resolveItemCategoryParent(app core.App, companyID string, parent *int64, exclude string) (string, error) {
	if parent == nil || *parent == 0 {
		return "", nil
	}
	if *parent < 0 || *parent > ledger.MaxSafeCents {
		return "", invalidField("parent_id", "Choose a valid parent category.")
	}
	if exclude != "" {
		// A category cannot be its own parent.
		current, err := itemCategoryRecord(app, companyID, *parent)
		if err != nil {
			return "", invalidField("parent_id", "Choose a valid parent category.")
		}
		if current.Id == exclude {
			return "", invalidField("parent_id", "A category cannot be its own parent.")
		}
		return current.Id, nil
	}
	rec, err := itemCategoryRecord(app, companyID, *parent)
	if err != nil {
		return "", invalidField("parent_id", "Choose a valid parent category.")
	}
	return rec.Id, nil
}

func itemCategoryDescendsFrom(app core.App, companyID, parentRecordID, categoryRecordID string) (bool, error) {
	seen := map[string]bool{}
	for parentRecordID != "" && !seen[parentRecordID] {
		seen[parentRecordID] = true
		if parentRecordID == categoryRecordID {
			return true, nil
		}
		rec, err := app.FindRecordById(collectionItemCategories, parentRecordID)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if rec.GetString("company") != companyID {
			return false, nil
		}
		parentRecordID = rec.GetString("parent")
	}
	return false, nil
}

func deleteItemCategory(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, existing *core.Record) (bool, error) {
	if existing == nil {
		return false, access.ErrCrossTenantRecord
	}
	used, err := app.CountRecords("items", dbx.NewExp("item_category = {:category}", dbx.Params{"category": existing.Id}))
	if err != nil {
		return false, err
	}
	if used > 0 {
		return false, invalidField("id", "This category is used by an item and cannot be deleted.")
	}
	children, err := app.CountRecords(collectionItemCategories,
		dbx.NewExp("parent = {:parent}", dbx.Params{"parent": existing.Id}))
	if err != nil {
		return false, err
	}
	if children > 0 {
		return false, invalidField("id", "Move or delete the sub-categories first.")
	}
	if err := app.Delete(existing); err != nil {
		return false, err
	}
	return true, nil
}

func deleteStaffItemCategory(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant) (int, any, error) {
	id, err := staffReferenceListID("item-categories", e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	existing, err := itemCategoryRecord(app, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	if _, err := deleteItemCategory(e, app, tenant, existing); err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, nil
}
