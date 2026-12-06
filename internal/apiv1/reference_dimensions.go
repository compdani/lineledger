package apiv1

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/audit"
	"github.com/compdani/lineledger/internal/ledger"
)

// The three reporting-dimension reference lists mirror Laravel's
// classifications, locations and funds settings pages. They are staff-only;
// Laravel mounts no REST v1 route for them, so there is no machine adapter.
const (
	collectionClassifications = "classifications"
	collectionLocations       = "locations"
	collectionFunds           = "funds"

	classificationSequenceScope = "classifications.public_id"
	locationSequenceScope       = "locations.public_id"
	fundSequenceScope           = "funds.public_id"

	auditActionClassificationCreated = "classification.created"
	auditActionClassificationUpdated = "classification.updated"
	auditActionClassificationDeleted = "classification.deleted"
	auditActionLocationCreated       = "location.created"
	auditActionLocationUpdated       = "location.updated"
	auditActionLocationDeleted       = "location.deleted"
	auditActionFundCreated           = "fund.created"
	auditActionFundUpdated           = "fund.updated"
	auditActionFundDeleted           = "fund.deleted"

	resourceTypeClassification = "classification"
	resourceTypeLocation       = "location"
	resourceTypeFund           = "fund"
)

type dimensionReferenceInput struct {
	Name     string          `json:"name"`
	IsActive json.RawMessage `json:"is_active"`
	FundType json.RawMessage `json:"fund_type"`
}

type dimensionReferenceWrite struct {
	name     string
	isActive *bool
	fundType string
}

func persistClassification(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, existing *core.Record) (int, any, error) {
	return persistDimensionReference(e, app, tenant, existing, dimensionSpec{
		collection: collectionClassifications, sequenceScope: classificationSequenceScope,
		resourceType: resourceTypeClassification, auditCreated: auditActionClassificationCreated,
		auditUpdated: auditActionClassificationUpdated,
	})
}

func persistLocation(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, existing *core.Record) (int, any, error) {
	return persistDimensionReference(e, app, tenant, existing, dimensionSpec{
		collection: collectionLocations, sequenceScope: locationSequenceScope,
		resourceType: resourceTypeLocation, auditCreated: auditActionLocationCreated,
		auditUpdated: auditActionLocationUpdated,
	})
}

func persistFund(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, existing *core.Record) (int, any, error) {
	return persistDimensionReference(e, app, tenant, existing, dimensionSpec{
		collection: collectionFunds, sequenceScope: fundSequenceScope,
		resourceType: resourceTypeFund, auditCreated: auditActionFundCreated,
		auditUpdated: auditActionFundUpdated, fund: true,
	})
}

type dimensionSpec struct {
	collection    string
	sequenceScope string
	resourceType  string
	auditCreated  string
	auditUpdated  string
	fund          bool
}

func persistDimensionReference(
	e *core.RequestEvent,
	app core.App,
	tenant *access.AuthorizedTenant,
	existing *core.Record,
	spec dimensionSpec,
) (int, any, error) {
	status := http.StatusCreated
	if existing != nil {
		status = http.StatusOK
	}
	var body dimensionReferenceInput
	if err := decodeBody(e, &body, false); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr.Field == "name" {
			return 0, nil, invalidField("name", "The name field must be a string.")
		}
		if errors.As(err, &typeErr) && typeErr.Field != "" {
			return 0, nil, invalidField(typeErr.Field, "The field has an invalid value.")
		}
		return 0, nil, invalidField("body", "Submit one valid JSON object.")
	}
	write, err := resolveDimensionReference(&body, spec)
	if err != nil {
		return 0, nil, err
	}

	duplicate, err := app.FindFirstRecordByFilter(spec.collection,
		"company = {:company} && name = {:name}",
		dbx.Params{"company": tenant.Company.Id, "name": write.name})
	if err == nil && duplicate != nil && (existing == nil || duplicate.Id != existing.Id) {
		return 0, nil, invalidField("name", "The name has already been taken.")
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, nil, err
	}

	rec := existing
	if rec == nil {
		publicID, err := ledger.NextSequence(app, spec.sequenceScope)
		if err != nil {
			return 0, nil, err
		}
		col, err := app.FindCollectionByNameOrId(spec.collection)
		if err != nil {
			return 0, nil, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", publicID)
		rec.Set("company", tenant.Company.Id)
	}
	rec.Set("name", write.name)
	if spec.fund {
		if write.fundType != "" {
			rec.Set("fund_type", write.fundType)
		} else if existing == nil {
			rec.Set("fund_type", "restricted")
		}
	}
	if write.isActive != nil {
		rec.Set("is_active", *write.isActive)
	} else if existing == nil {
		rec.Set("is_active", true)
	}
	if err := app.Save(rec); err != nil {
		return 0, nil, err
	}

	resource := ProjectDimensionReference(rec)
	action := spec.auditCreated
	payload := map[string]any{"public_id": rec.GetInt64("public_id"), "after": resource}
	if existing != nil {
		action = spec.auditUpdated
		payload["before"] = ProjectDimensionReference(existing)
	}
	if err := appendDimensionAudit(app, tenant, action, spec.resourceType, rec.Id, payload); err != nil {
		return 0, nil, err
	}
	return status, envelope{Data: resource}, nil
}

func resolveDimensionReference(body *dimensionReferenceInput, spec dimensionSpec) (dimensionReferenceWrite, error) {
	fields := make(map[string][]string)
	write := dimensionReferenceWrite{name: strings.TrimSpace(body.Name)}
	switch {
	case write.name == "":
		fields["name"] = []string{"The name field is required."}
	case utf8.RuneCountInString(write.name) > 255:
		fields["name"] = []string{"The name field must not be greater than 255 characters."}
	}
	if active, set, valid := paymentTermOptionalBool(body.IsActive); !valid {
		fields["is_active"] = []string{"The is active field must be true or false."}
	} else if set {
		write.isActive = &active
	}
	if spec.fund {
		if len(body.FundType) > 0 && string(body.FundType) != "null" {
			var value string
			if err := json.Unmarshal(body.FundType, &value); err != nil {
				fields["fund_type"] = []string{"The fund type field must be a string."}
			} else {
				value = strings.TrimSpace(value)
				switch value {
				case "general", "restricted", "endowment":
					write.fundType = value
				default:
					fields["fund_type"] = []string{"The selected fund type is invalid."}
				}
			}
		}
	}
	if len(fields) > 0 {
		return write, &validationError{fields}
	}
	return write, nil
}

func deleteDimensionReference(
	e *core.RequestEvent,
	app core.App,
	tenant *access.AuthorizedTenant,
	existing *core.Record,
	spec dimensionSpec,
) (int, any, error) {
	if existing == nil {
		id, err := dimensionReferenceID(e.Request.PathValue("id"))
		if err != nil {
			return 0, nil, err
		}
		existing, err = dimensionReferenceRecord(app, tenant.Company.Id, spec.collection, id)
		if err != nil {
			return 0, nil, err
		}
	}
	if err := checkDeleteReferences(app, existing, "The record is used by other records."); err != nil {
		return 0, nil, err
	}
	payload := map[string]any{"public_id": existing.GetInt64("public_id"), "before": ProjectDimensionReference(existing)}
	if err := app.Delete(existing); err != nil {
		return 0, nil, err
	}
	action := auditActionClassificationDeleted
	if spec.resourceType == resourceTypeLocation {
		action = auditActionLocationDeleted
	} else if spec.resourceType == resourceTypeFund {
		action = auditActionFundDeleted
	}
	if err := appendDimensionAudit(app, tenant, action, spec.resourceType, existing.Id, payload); err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, nil
}

func classificationRecord(app core.App, company string, id int64) (*core.Record, error) {
	return dimensionReferenceRecord(app, company, collectionClassifications, id)
}

func locationRecord(app core.App, company string, id int64) (*core.Record, error) {
	return dimensionReferenceRecord(app, company, collectionLocations, id)
}

func fundRecord(app core.App, company string, id int64) (*core.Record, error) {
	return dimensionReferenceRecord(app, company, collectionFunds, id)
}

func dimensionReferenceRecord(app core.App, company, collection string, id int64) (*core.Record, error) {
	rec, err := app.FindFirstRecordByFilter(collection,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": company, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrCrossTenantRecord
	}
	return rec, err
}

func dimensionReferenceID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || id > ledger.MaxSafeCents {
		return 0, access.ErrCrossTenantRecord
	}
	return id, nil
}

func ProjectDimensionReference(rec *core.Record) map[string]any {
	row := map[string]any{
		"id":        rec.GetInt64("public_id"),
		"record_id": rec.Id,
		"name":      rec.GetString("name"),
		"is_active": rec.GetBool("is_active"),
	}
	if rec.Collection().Name == collectionFunds {
		fundType := rec.GetString("fund_type")
		if fundType == "" {
			fundType = "restricted"
		}
		row["fund_type"] = fundType
		row["is_default"] = rec.GetBool("is_default")
	}
	return row
}

func appendDimensionAudit(app core.App, tenant *access.AuthorizedTenant, action, resourceType, resourceID string, payload map[string]any) error {
	actorCollection := strings.TrimSpace(tenant.Principal.Collection)
	if actorCollection == "" {
		actorCollection = string(tenant.Principal.Kind)
	}
	return audit.Append(app, audit.Event{
		RequestDetails:  tenant.Principal.AuditRequest,
		CompanyID:       tenant.Company.Id,
		ActorCollection: actorCollection,
		ActorID:         tenant.Principal.ActorID,
		Action:          action,
		ResourceType:    resourceType,
		ResourceID:      resourceID,
		OccurredAt:      time.Now().UTC(),
		Payload:         payload,
	})
}
