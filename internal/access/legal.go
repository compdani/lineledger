package access

import (
	"errors"
	"net/http"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
)

const legalAcceptancePath = "/api/lineledger/legal/accept"

type legalDocument struct {
	Key     string `json:"key"`
	Version string `json:"version"`
	URL     string `json:"url"`
}

func legalDocuments(requirements []LegalDocumentRequirement) ([]legalDocument, error) {
	var documents []legalDocument
	for _, requirement := range requirements {
		switch requirement.Key {
		case "terms", "privacy":
			documents = append(documents, legalDocument{Key: requirement.Key, Version: requirement.Version, URL: "/" + requirement.Key + ".html"})
		default:
			return nil, errors.New("unsupported required legal document")
		}
	}
	return documents, nil
}

func (a *Access) acceptLegal(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	if _, err := a.legalStaff(e, e.App); err != nil {
		return err
	}
	var form struct {
		Accepted  bool `json:"accepted"`
		Documents []struct {
			Key     string `json:"key"`
			Version string `json:"version"`
		} `json:"documents"`
	}
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 4096)
	if err := e.BindBody(&form); err != nil || !form.Accepted || len(form.Documents) == 0 {
		return e.BadRequestError("Explicit acceptance of the displayed documents is required.", nil)
	}

	submitted := make(map[string]string, len(form.Documents))
	for _, doc := range form.Documents {
		if _, duplicate := submitted[doc.Key]; duplicate {
			return e.BadRequestError("Submit each document once.", nil)
		}
		submitted[doc.Key] = doc.Version
	}

	err := e.App.RunInTransaction(func(txApp core.App) error {
		staff, err := a.legalStaff(e, txApp)
		if err != nil {
			return err
		}
		current := make(map[string]string, len(a.opts.RequiredLegalDocs))
		for _, requirement := range a.opts.RequiredLegalDocs {
			current[requirement.Key] = requirement.Version
		}
		for key, version := range submitted {
			if actual, ok := current[key]; !ok || actual != version {
				return e.Error(http.StatusConflict, "The required documents have changed. Review them again.", nil)
			}
		}
		pending, err := OutstandingLegalDocuments(txApp, staff.ActorID, a.opts.RequiredLegalDocs)
		if err != nil {
			return err
		}
		// Validate coverage before any insert. A replay of current versions after
		// a successful submission leaves their original timestamps intact.
		for _, required := range pending {
			if submitted[required.Key] != required.Version {
				return e.Error(http.StatusConflict, "Review and accept all required documents.", nil)
			}
		}
		if len(pending) == 0 {
			return nil
		}

		collection, err := txApp.FindCachedCollectionByNameOrId(auth.CollectionLegalAcceptances)
		if err != nil {
			return err
		}
		acceptedAt := time.Now().UTC()
		userAgent := []rune(e.Request.UserAgent())
		if len(userAgent) > 512 {
			userAgent = userAgent[:512]
		}
		for _, doc := range pending {
			record := core.NewRecord(collection)
			record.Set("user", staff.ActorID)
			record.Set("document_key", doc.Key)
			record.Set("version", doc.Version)
			record.Set("accepted_at", acceptedAt)
			record.Set("ip_address", e.RealIP())
			record.Set("user_agent", string(userAgent))
			if err := txApp.Save(record); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return e.NoContent(http.StatusNoContent)
}

func (a *Access) legalStaff(e *core.RequestEvent, app core.App) (*Principal, error) {
	principal, err := a.AuthenticateRequest(app, e)
	if err != nil {
		return nil, ToAPIError(e, err)
	}
	if !principal.IsStaff() {
		return nil, e.ForbiddenError("Only staff can record this acceptance.", nil)
	}
	return principal, nil
}
