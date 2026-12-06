package ledger

import (
	"regexp"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

var chequeNumberDigits = regexp.MustCompile(`^(.*?)([0-9]+)([^0-9]*)$`)

func incrementChequeNumber(value string) string {
	parts := chequeNumberDigits.FindStringSubmatch(value)
	if parts == nil {
		return ""
	}
	number, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || number == 1<<63-1 {
		return ""
	}
	next := strconv.FormatInt(number+1, 10)
	return parts[1] + strings.Repeat("0", max(0, len(parts[2])-len(next))) + next + parts[3]
}

// ChequeNumberTaken includes voided and soft-deleted cheques, since their
// numbers belong to the same chequebook. Only a cheque being edited is excluded.
func ChequeNumberTaken(app core.App, companyID, accountID, number, exceptCheque string) (bool, error) {
	if number == "" || accountID == "" {
		return false, nil
	}
	var taken bool
	err := app.DB().NewQuery(`
		SELECT EXISTS (
			SELECT 1 FROM cheques WHERE company = {:company} AND bank_account = {:account}
			  AND cheque_no = {:number} AND id != {:except}
		) OR EXISTS (
			SELECT 1 FROM payroll_cheques WHERE company = {:company} AND bank_account = {:account}
			  AND cheque_no = {:number}
		)
	`).Bind(dbx.Params{"company": companyID, "account": accountID, "number": number, "except": exceptCheque}).Row(&taken)
	return taken, err
}

// NextChequeNumber suggests a number. Staff may save an already-used number.
func NextChequeNumber(app core.App, companyID, accountID string) (string, error) {
	candidate := "1001"
	if accountID == "" {
		return candidate, nil
	}
	var recent []string
	err := app.DB().NewQuery(`
		SELECT cheque_no FROM cheques
		WHERE company = {:company} AND bank_account = {:account}
		ORDER BY public_id DESC LIMIT 50
	`).Bind(dbx.Params{"company": companyID, "account": accountID}).Column(&recent)
	if err != nil {
		return "", err
	}
	for _, number := range recent {
		if next := incrementChequeNumber(number); next != "" {
			candidate = next
			break
		}
	}
	for range 1000 {
		taken, err := ChequeNumberTaken(app, companyID, accountID, candidate, "")
		if err != nil {
			return "", err
		}
		if !taken {
			break
		}
		next := incrementChequeNumber(candidate)
		if next == "" {
			break
		}
		candidate = next
	}
	return candidate, nil
}
