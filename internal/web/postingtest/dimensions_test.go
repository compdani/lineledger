package postingtest

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// TestDimensionReferenceListsCRUD covers the Vue reference-list tabs and the
// staff routes behind them: classes, locations and funds create, list, edit,
// deactivate and delete, stay tenant-scoped, and reject a duplicate name or an
// invalid fund type.
func TestDimensionReferenceListsCRUD(t *testing.T) {
	f := newTemplateRouteFixture(t)
	base := "/api/lineledger/companies/template-fixture/reference-lists"

	classification := f.do(t, http.MethodPost, base+"/classifications",
		`{"name":"East Region","is_active":true}`, nil, http.StatusCreated)
	classID := referenceListPublicID(t, classification)

	location := f.do(t, http.MethodPost, base+"/locations",
		`{"name":"Chapel A","is_active":true}`, nil, http.StatusCreated)
	locationID := referenceListPublicID(t, location)

	fund := f.do(t, http.MethodPost, base+"/funds",
		`{"name":"General Fund","fund_type":"general","is_active":true}`, nil, http.StatusCreated)
	fundID := referenceListPublicID(t, fund)
	var fundRow struct {
		Data struct {
			FundType string `json:"fund_type"`
		} `json:"data"`
	}
	if err := json.Unmarshal(fund.Body.Bytes(), &fundRow); err != nil || fundRow.Data.FundType != "general" {
		t.Fatalf("fund row = %s (%v)", fund.Body, err)
	}

	for kind, name := range map[string]string{
		"classifications": "East Region",
		"locations":       "Chapel A",
		"funds":           "General Fund",
	} {
		list := f.do(t, http.MethodGet, base+"/"+kind, "", nil, http.StatusOK)
		if !strings.Contains(list.Body.String(), `"name":"`+name+`"`) {
			t.Fatalf("%s list missing %q: %s", kind, name, list.Body)
		}
		duplicate := f.do(t, http.MethodPost, base+"/"+kind, `{"name":"`+name+`"}`, nil, http.StatusUnprocessableEntity)
		if !strings.Contains(duplicate.Body.String(), "already been taken") {
			t.Fatalf("%s duplicate body = %s", kind, duplicate.Body)
		}
	}

	updated := f.do(t, http.MethodPut, base+"/classifications/"+fmtID(classID),
		`{"name":"East Region HQ","is_active":false}`, nil, http.StatusOK)
	if !strings.Contains(updated.Body.String(), `"is_active":false`) {
		t.Fatalf("classification update = %s", updated.Body)
	}

	if invalid := f.do(t, http.MethodPost, base+"/funds",
		`{"name":"Bad Fund","fund_type":"other"}`, nil, http.StatusUnprocessableEntity); !strings.Contains(invalid.Body.String(), "fund_type") {
		t.Fatalf("invalid fund type = %s", invalid.Body)
	}

	// The same owner belongs to the other company, so the row id, not
	// membership, must refuse the cross-tenant edit and delete.
	other := "/api/lineledger/companies/other-fixture/reference-lists"
	f.do(t, http.MethodPut, other+"/locations/"+fmtID(locationID),
		`{"name":"Stolen"}`, nil, http.StatusNotFound)
	f.do(t, http.MethodDelete, other+"/classifications/"+fmtID(classID), "", nil, http.StatusNotFound)

	f.do(t, http.MethodDelete, base+"/classifications/"+fmtID(classID), "", nil, http.StatusNoContent)
	f.do(t, http.MethodDelete, base+"/locations/"+fmtID(locationID), "", nil, http.StatusNoContent)
	f.do(t, http.MethodDelete, base+"/funds/"+fmtID(fundID), "", nil, http.StatusNoContent)
}

func fmtID(id int64) string {
	return strconv.FormatInt(id, 10)
}
