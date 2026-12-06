package apiv1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/ledger"
)

const taxPaymentsPath = "/tax-return-payments"

func registerTaxPaymentRoutes(v1 *router.RouterGroup[*core.RequestEvent], keys *Keys, limits *requestLimits) {
	const resource = "tax-return-payments"
	v1.GET(taxPaymentsPath, resourceRoute(keys, limits, resource, false, listTaxPayments))
	v1.GET(taxPaymentsPath+"/{id}", resourceRoute(keys, limits, resource, false, showTaxPayment))
	v1.POST(taxPaymentsPath, resourceRoute(keys, limits, resource, true, saveTaxPayment))
	v1.PUT(taxPaymentsPath+"/{id}", resourceRoute(keys, limits, resource, true, saveTaxPayment))
	v1.PATCH(taxPaymentsPath+"/{id}", resourceRoute(keys, limits, resource, true, saveTaxPayment))
	v1.DELETE(taxPaymentsPath+"/{id}", resourceRoute(keys, limits, resource, true, deleteTaxPayment))
	v1.POST(taxPaymentsPath+"/{id}/post", resourceRoute(keys, limits, resource, true, postTaxPayment))
}

func listTaxPayments(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	return listNumberedCollection(e, app, tenant, numberedCollectionView{
		table: ledger.CollectionTaxReturnPayments, date: "payment_date", number: "payment_no", reference: "reference",
		draftStatus: "draft", sorts: map[string]string{"payment_date": "payment_date", "payment_no": "payment_no", "total_cents": "total_cents", "id": "public_id"},
	}, func(tx core.App, rec *core.Record) (ledger.TaxPayment, error) {
		return ledger.ReadTaxPayment(tx, rec), nil
	})
}

func showTaxPayment(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, _ *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	record, err := taxRecord(app, ledger.CollectionTaxReturnPayments, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, envelope{Data: ledger.ReadTaxPayment(app, record)}, nil
}

func saveTaxPayment(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	status, id := http.StatusCreated, int64(0)
	if e.Request.PathValue("id") != "" {
		var err error
		id, err = bankingPublicID(e.Request.PathValue("id"))
		if err != nil {
			return 0, nil, err
		}
		if _, err := taxRecord(app, ledger.CollectionTaxReturnPayments, tenant.Company.Id, id); err != nil {
			return 0, nil, err
		}
		status = http.StatusOK
	}
	var input struct {
		ledger.TaxPaymentInput
		Net  json.RawMessage `json:"net_amount_cents"`
		Post json.RawMessage `json:"post"`
	}
	if err := decodeDocumentBody(e, &input, "post", "payment_no", "tax_return_id"); err != nil {
		return 0, nil, &validationError{map[string][]string{"body": {"Submit one valid tax return payment."}}}
	}
	fields := map[string][]string{}
	input.PaymentDate = validateDocumentDate(input.PaymentDate, "payment_date", true, fields)
	net, present, problem := itemOptionalInteger(input.Net, "net amount cents", 0, 999999999999)
	if problem == "" && !present {
		problem = "The net amount cents field is required."
	}
	itemReject(fields, "net_amount_cents", problem)
	input.TaxPaymentInput.Net = ledger.Cents(net)
	validateTaxPaymentFields(input.TaxPaymentInput, fields)
	post := id == 0
	if len(input.Post) != 0 {
		switch accountBoolean(input.Post) {
		case 0:
			post = false
		case 1:
		default:
			itemReject(fields, "post", "The post field must be true or false.")
		}
	}
	if len(fields) != 0 {
		return 0, nil, &validationError{fields}
	}
	if id == 0 && input.TaxReturnID == 0 {
		return 0, nil, invalidField("tax_return_id", "The tax return id field is required.")
	}
	if input.BankAccountID == 0 {
		return 0, nil, invalidField("bank_account_id", "The bank account id field is required.")
	}
	if err := validateDocumentReferences(app, tenant.Company.Id, nil,
		documentReference{"tax_return_id", ledger.CollectionTaxReturns, "status = 'filed'", input.TaxReturnID},
		documentReference{"bank_account_id", ledger.CollectionAccounts, "deleted_at = '' && subtype = 'bank'", input.BankAccountID},
		documentReference{"payment_method_id", "payment_methods", "", int64Value(input.PaymentMethodID)},
		documentReference{"interest_account_id", ledger.CollectionAccounts, "deleted_at = ''", int64Value(input.InterestAccount)},
		documentReference{"penalty_account_id", ledger.CollectionAccounts, "deleted_at = ''", int64Value(input.PenaltyAccount)},
		documentReference{"commission_account_id", ledger.CollectionAccounts, "deleted_at = ''", int64Value(input.CommissionAccount)},
	); err != nil {
		return 0, nil, err
	}
	result, err := ledger.NewService(app, policy).SaveTaxPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, id, input.TaxPaymentInput, post)
	return status, envelope{Data: result}, taxFilingError(err)
}

func validateTaxPaymentFields(input ledger.TaxPaymentInput, fields map[string][]string) {
	switch input.Direction {
	case "":
		itemReject(fields, "direction", "The direction field is required.")
	case "incoming", "outgoing":
	default:
		itemReject(fields, "direction", "The selected direction is invalid.")
	}
	for _, field := range []struct {
		name, value string
		max         int
	}{
		{"payment_no", input.PaymentNo, 40},
		{"reference", input.Reference, 120},
		{"notes", input.Notes, 2000},
	} {
		if utf8.RuneCountInString(strings.TrimSpace(field.value)) > field.max {
			itemReject(fields, field.name, fmt.Sprintf("The %s field must not be greater than %d characters.", strings.ReplaceAll(field.name, "_", " "), field.max))
		}
	}
	for _, component := range []struct {
		name, article string
		amount        ledger.Cents
		account       *int64
		outgoingOnly  bool
	}{
		{"penalty", "A", input.Penalty, input.PenaltyAccount, true},
		{"interest", "An", input.Interest, input.InterestAccount, false},
		{"commission", "A", input.Commission, input.CommissionAccount, true},
	} {
		switch {
		case component.amount < 0 || component.amount > 999999999999:
			itemReject(fields, component.name+"_cents", "The "+component.name+" cents field must be between 0 and 999999999999.")
		case component.amount == 0:
		case component.outgoingOnly && input.Direction == "incoming":
			itemReject(fields, component.name+"_cents", strings.ToUpper(component.name[:1])+component.name[1:]+" is only valid on outgoing payments.")
		case int64Value(component.account) == 0:
			itemReject(fields, component.name+"_account_id", component.article+" "+component.name+" account is required when a "+component.name+" amount is set.")
		}
	}
}

func postTaxPayment(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	result, err := ledger.NewService(app, policy).PostTaxPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
	return http.StatusOK, envelope{Data: result}, taxFilingError(err)
}

func deleteTaxPayment(e *core.RequestEvent, app core.App, tenant *access.AuthorizedTenant, policy *access.Access) (int, any, error) {
	id, err := bankingPublicID(e.Request.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	result, err := ledger.NewService(app, policy).DeleteTaxPayment(e.Request.Context(), tenant.Principal, tenant.Company.Id, id)
	if err != nil {
		return 0, nil, taxFilingError(err)
	}
	if result.ID == 0 {
		return http.StatusNoContent, nil, nil
	}
	return http.StatusOK, envelope{Data: result}, nil
}
