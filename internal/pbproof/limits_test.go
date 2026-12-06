package pbproof

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/tools/search"
)

func TestNativeFieldAndQueryLimits(t *testing.T) {
	env := newProofEnv(t)
	alice := env.createStaff("alice.limits@example.test", true, true)
	company := env.createCompany("Limits Co", alice)
	env.createDocument(company, "limit probe", 100, "limit")
	token := env.signInStaff(t, alice.Email())

	t.Run("list perPage is capped", func(t *testing.T) {
		res := env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records?perPage=5000", nil, token)
		env.expectStatus(t, res, http.StatusOK, "oversized perPage request")
		if got := res.json(t)["perPage"].(float64); int(got) != search.MaxPerPage {
			t.Fatalf("perPage = %v, want the native cap %d", got, search.MaxPerPage)
		}
	})

	t.Run("filter length is capped", func(t *testing.T) {
		oversized := `title="` + strings.Repeat("a", search.MaxFilterLength) + `"`
		res := env.do(http.MethodGet, "/api/collections/"+documentsCollection+"/records?filter="+url.QueryEscape(oversized), nil, token)
		env.expectStatus(t, res, http.StatusBadRequest, "oversized filter")
	})

	t.Run("number field precision and bounds", func(t *testing.T) {
		create := func(t *testing.T, amount any, note string) httpResult {
			t.Helper()
			return env.do(http.MethodPost, "/api/collections/"+limitsCollection+"/records", map[string]any{
				"note":         note,
				"amount_cents": amount,
			}, token)
		}

		res := create(t, 1.5, "decimal")
		env.expectStatus(t, res, http.StatusBadRequest, "decimal number")
		if code := fieldErrorCode(t, res, "amount_cents"); code != "validation_only_int_constraint" {
			t.Fatalf("decimal error code = %q, want validation_only_int_constraint; body=%s", code, string(res.body))
		}

		res = create(t, float64(9007199254740992), "too-large")
		env.expectStatus(t, res, http.StatusBadRequest, "number above safe integer bound")
		if code := fieldErrorCode(t, res, "amount_cents"); code != "validation_max_number_constraint" {
			t.Fatalf("max error code = %q, want validation_max_number_constraint; body=%s", code, string(res.body))
		}

		res = create(t, float64(9007199254740991), "max-safe")
		env.expectStatus(t, res, http.StatusOK, "max safe integer")

		res = create(t, -1, "negative")
		env.expectStatus(t, res, http.StatusBadRequest, "negative number")
		if code := fieldErrorCode(t, res, "amount_cents"); code != "validation_min_number_constraint" {
			t.Fatalf("min error code = %q, want validation_min_number_constraint; body=%s", code, string(res.body))
		}

		res = create(t, 1, strings.Repeat("x", 21))
		env.expectStatus(t, res, http.StatusBadRequest, "text over max")
		if code := fieldErrorCode(t, res, "note"); code != "validation_max_text_constraint" {
			t.Fatalf("text error code = %q, want validation_length_out_of_range; body=%s", code, string(res.body))
		}
	})
}

func fieldErrorCode(t *testing.T, res httpResult, field string) string {
	t.Helper()
	data, _ := res.json(t)["data"].(map[string]any)
	fieldErr, _ := data[field].(map[string]any)
	code, _ := fieldErr["code"].(string)
	return code
}
