package ledger

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// PullTimeEntriesSource marks manual earnings owned by the time-entry pull.
const PullTimeEntriesSource = "time_entries"

type pulledTimeEntry struct {
	ID        string `db:"id"`
	Date      string `db:"date_worked"`
	Hours     string `db:"hours"`
	PayCode   string `db:"pay_code"`
	ContactID string `db:"contact"`
}

// PullTimeEntriesResult is the summary shown after a pull.
type PullTimeEntriesResult struct {
	Employees       int                `json:"employees"`
	Entries         int                `json:"entries"`
	Hours           float64            `json:"hours"`
	HourlyEmployees int                `json:"hourly_employees"`
	OutsidePeriod   int                `json:"outside_period"`
	SalariedRegular int                `json:"salaried_regular"`
	ByCode          map[string]float64 `json:"by_code"`
}

// PullTimeEntriesIntoPayRun pulls each employee's approved, unconsumed time in
// the run's period into the run and recalculates it. Regular hours fill an
// hourly employee's hours; every other pay code becomes a manual earning. Each
// entry is claimed with a conditional update so two concurrent pulls cannot pay
// it twice, and a void releases the stamps so it can be pulled again.
func (s *Service) PullTimeEntriesIntoPayRun(ctx context.Context, actor *access.Principal, companyID string, payRunPublicID int64) (PullTimeEntriesResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return PullTimeEntriesResult{}, access.ErrInvalidActor
	}
	var out PullTimeEntriesResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, payrollAuthOptions)
		if err != nil {
			return err
		}
		run, err := findCompanyRecordByPublicID(txApp, CollectionPayRuns, tenant.Company.Id, payRunPublicID)
		if err != nil {
			return err
		}
		out, err = s.pullTimeEntriesInTx(txApp, tenant, run)
		return err
	})
	if txErr != nil {
		return PullTimeEntriesResult{}, txErr
	}
	return out, nil
}

func (s *Service) pullTimeEntriesInTx(txApp core.App, tenant *access.AuthorizedTenant, run *core.Record) (PullTimeEntriesResult, error) {
	status := run.GetString("status")
	if status != "draft" && status != "calculated" {
		return PullTimeEntriesResult{}, fmt.Errorf("%w: only a draft pay run can pull time entries", ErrDocumentConflict)
	}
	companyID := tenant.Company.Id
	if run.GetString("company") != companyID {
		return PullTimeEntriesResult{}, ErrDocumentNotFound
	}
	start := run.GetString("period_start")
	end := run.GetString("period_end")
	threshold, err := optionalHoursThreshold(tenant.Company.GetString("payroll_overtime_weekly_threshold_hours"))
	if err != nil {
		return PullTimeEntriesResult{}, err
	}
	result := PullTimeEntriesResult{ByCode: map[string]float64{}}

	// Contacts whose hours the previous pull produced: when their qualifying
	// entries disappear, their typed hours must not keep paying the old amount.
	previous, err := txApp.FindRecordsByFilter(CollectionTimeEntries,
		"company = {:company} && pay_run = {:run}", "contact", 0, 0,
		dbx.Params{"company": companyID, "run": run.Id})
	if err != nil {
		return PullTimeEntriesResult{}, err
	}
	previouslyPulled := map[string]bool{}
	for _, entry := range previous {
		previouslyPulled[entry.GetString("contact")] = true
	}
	// Release this run's stamps; a re-pull recomputes from current truth.
	if _, err := txApp.DB().NewQuery(
		"UPDATE time_entries SET pay_run = '' WHERE company = {:company} AND pay_run = {:run}",
	).Bind(dbx.Params{"company": companyID, "run": run.Id}).Execute(); err != nil {
		return PullTimeEntriesResult{}, err
	}

	items, err := payrollRunItems(txApp, run)
	if err != nil {
		return PullTimeEntriesResult{}, err
	}
	input := PayRunInput{
		PayRunNo:          run.GetString("pay_run_no"),
		PayrollScheduleID: lookupRecordPublicID(txApp, CollectionPayrollSchedules, run.GetString("payroll_schedule")),
		PayFrequency:      run.GetString("pay_frequency"),
		PeriodStart:       start,
		PeriodEnd:         end,
		PayDate:           run.GetString("pay_date"),
		Items:             make([]PayRunLineInput, 0, len(items)),
		preserveGenerated: true,
	}
	if bankID := run.GetString("bank_account"); bankID != "" {
		if bank, err := txApp.FindRecordById(CollectionAccounts, bankID); err == nil && bank != nil && bank.GetString("company") == companyID {
			input.BankAccountID = bank.GetInt64("public_id")
		}
	}

	type claimSet struct {
		contactRecordID string
		entryIDs        []string
	}
	var claims []claimSet
	var contactRecordIDs []string

	for _, item := range items {
		contactRecordID := item.GetString("contact")
		if contactRecordID == "" {
			return PullTimeEntriesResult{}, fmt.Errorf("%w: pay run item has no employee", ErrInvalidDocument)
		}
		contactRecordIDs = append(contactRecordIDs, contactRecordID)
		profile, err := payrollProfileForItem(txApp, item)
		if err != nil {
			return PullTimeEntriesResult{}, err
		}
		isHourly := profile.GetString("pay_type") == "hourly"
		if isHourly {
			result.HourlyEmployees++
		}
		entries, err := approvedTimeEntriesForPull(txApp, companyID, contactRecordID, start, end)
		if err != nil {
			return PullTimeEntriesResult{}, err
		}
		if !isHourly {
			filtered := entries[:0]
			for _, entry := range entries {
				if entry.PayCode == timeEntryPayCodeRegular {
					result.SalariedRegular++
					continue
				}
				filtered = append(filtered, entry)
			}
			entries = filtered
		}

		line := PayRunLineInput{ContactID: lookupRecordPublicID(txApp, access.CollectionContacts, contactRecordID)}
		var operator []PayrollManualEarningInput
		var stored []PayrollManualEarning
		if err := item.UnmarshalJSONField("manual_earnings", &stored); err != nil {
			return PullTimeEntriesResult{}, err
		}
		for _, earning := range stored {
			// The pull also replaces hand-typed overtime, as Laravel does, so
			// typed and pulled overtime are never both paid.
			if earning.Source == PullTimeEntriesSource || (earning.Source == "" && earning.Code == "overtime") {
				continue
			}
			inputEarning := earning.PayrollManualEarningInput
			inputEarning.Source = ""
			operator = append(operator, inputEarning)
		}
		line.ManualEarnings = operator

		// Only hourly pay comes from the pull. A salary typed over by the
		// operator survives a second pull.
		if isHourly && previouslyPulled[contactRecordID] {
			line.Hours = ""
			line.RegularPayCents = 0
		} else {
			line.Hours = item.GetString("hours")
			line.RegularPayCents = Cents(item.GetInt64("regular_pay_cents"))
		}

		if len(entries) == 0 {
			if isHourly && previouslyPulled[contactRecordID] {
				// The typed hours came from the prior pull and its entries no
				// longer qualify: clear them so the hours are not paid again.
				line.Hours = ""
			}
			if isHourly && strings.TrimSpace(line.Hours) == "" {
				line.Hours = "0.00"
			}
			input.Items = append(input.Items, line)
			continue
		}

		pools := map[string][]pulledTimeEntry{}
		for _, entry := range entries {
			pools[entry.PayCode] = append(pools[entry.PayCode], entry)
		}
		autoOvertime := 0.0
		if isHourly {
			regular, overtime := splitPulledEntries(pools[timeEntryPayCodeRegular], threshold)
			autoOvertime = overtime
			line.Hours = formatHours(regular)
			line.RegularPayCents = 0
			if regular > 0 {
				result.ByCode[timeEntryPayCodeRegular] += regular
				result.Hours += regular
			}
		}
		for _, code := range slices.Sorted(maps.Keys(pools)) {
			pool := pools[code]
			if code == timeEntryPayCodeRegular {
				continue
			}
			hours := sumPulledHours(pool)
			if code == "overtime" {
				hours += autoOvertime
				autoOvertime = 0
			}
			if hours <= 0 {
				continue
			}
			line.ManualEarnings = append(line.ManualEarnings, PayrollManualEarningInput{
				Code:         code,
				Name:         timeEntryPayCodeLabel(txApp, companyID, code),
				CalcKind:     "hours",
				Hours:        formatHours(hours),
				MultiplierBP: timeEntryEarningMultiplier(code, profile),
				Source:       PullTimeEntriesSource,
			})
			result.ByCode[code] += hours
			result.Hours += hours
		}
		if autoOvertime > 0 {
			line.ManualEarnings = append(line.ManualEarnings, PayrollManualEarningInput{
				Code:         "overtime",
				Name:         timeEntryPayCodeLabel(txApp, companyID, "overtime"),
				CalcKind:     "hours",
				Hours:        formatHours(autoOvertime),
				MultiplierBP: 15000,
				Source:       PullTimeEntriesSource,
			})
			result.ByCode["overtime"] += autoOvertime
			result.Hours += autoOvertime
		}
		result.Employees++
		result.Entries += len(entries)
		ids := make([]string, 0, len(entries))
		for _, entry := range entries {
			ids = append(ids, entry.ID)
		}
		claims = append(claims, claimSet{contactRecordID: contactRecordID, entryIDs: ids})
		input.Items = append(input.Items, line)
	}

	var calculated PayRunResult
	if err := s.calculatePayRunInTx(txApp, tenant, run.GetInt64("public_id"), input, &calculated); err != nil {
		return PullTimeEntriesResult{}, err
	}

	for _, claim := range claims {
		if len(claim.entryIDs) == 0 {
			continue
		}
		params := dbx.Params{"company": companyID, "run": run.Id}
		placeholders := make([]string, 0, len(claim.entryIDs))
		for i, id := range claim.entryIDs {
			key := fmt.Sprintf("id%d", i)
			placeholders = append(placeholders, "{:"+key+"}")
			params[key] = id
		}
		res, err := txApp.DB().NewQuery(
			"UPDATE time_entries SET pay_run = {:run} WHERE company = {:company} AND pay_run = '' AND id IN (" + strings.Join(placeholders, ",") + ")",
		).Bind(params).Execute()
		if err != nil {
			return PullTimeEntriesResult{}, err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return PullTimeEntriesResult{}, err
		}
		if affected != int64(len(claim.entryIDs)) {
			return PullTimeEntriesResult{}, fmt.Errorf("%w: another pay run claimed some of these time entries while pulling — pull again", ErrDocumentConflict)
		}
	}

	if len(contactRecordIDs) > 0 {
		params := dbx.Params{"company": companyID, "start": start, "end": end}
		placeholders := make([]string, 0, len(contactRecordIDs))
		for i, id := range contactRecordIDs {
			key := fmt.Sprintf("contact%d", i)
			placeholders = append(placeholders, "{:"+key+"}")
			params[key] = id
		}
		var outside int64
		err := txApp.DB().NewQuery(
			"SELECT COUNT(*) FROM time_entries WHERE company = {:company} AND status = 'approved' AND pay_run = '' AND (date_worked < {:start} OR date_worked > {:end}) AND contact IN (" + strings.Join(placeholders, ",") + ")",
		).Bind(params).Row(&outside)
		if err != nil {
			return PullTimeEntriesResult{}, err
		}
		result.OutsidePeriod = int(outside)
	}
	return result, nil
}

func approvedTimeEntriesForPull(txApp core.App, companyID, contactID, start, end string) ([]pulledTimeEntry, error) {
	var rows []pulledTimeEntry
	err := txApp.DB().NewQuery(`
		SELECT e.id, e.contact, e.date_worked, e.hours, e.pay_code
		FROM time_entries e
		LEFT JOIN time_off_requests r ON r.id = e.time_off_request AND r.company = e.company
		WHERE e.company = {:company} AND e.contact = {:contact}
			AND e.status = 'approved' AND e.pay_run = ''
			AND e.date_worked >= {:start} AND e.date_worked <= {:end}
			AND (e.time_off_request = '' OR (r.status != 'denied' AND r.status != 'cancelled'))
		ORDER BY e.date_worked, e.id
	`).Bind(dbx.Params{"company": companyID, "contact": contactID, "start": start, "end": end}).All(&rows)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func splitPulledEntries(entries []pulledTimeEntry, threshold *float64) (regular, overtime float64) {
	if len(entries) == 0 {
		return 0, 0
	}
	if threshold == nil || *threshold <= 0 {
		return sumPulledHours(entries), 0
	}
	weeks := map[string]float64{}
	for _, entry := range entries {
		key := isoWeekKey(entry.Date)
		weeks[key] += mustParseDecimal(entry.Hours)
	}
	for _, hours := range weeks {
		regular += math.Min(hours, *threshold)
		overtime += math.Max(0, hours-*threshold)
	}
	return regular, overtime
}

func isoWeekKey(date string) string {
	parsed, err := time.Parse(time.DateOnly, strings.TrimSpace(date))
	if err != nil {
		return date
	}
	year, week := parsed.ISOWeek()
	return fmt.Sprintf("%04d-%02d", year, week)
}

func sumPulledHours(entries []pulledTimeEntry) float64 {
	var total float64
	for _, entry := range entries {
		total += mustParseDecimal(entry.Hours)
	}
	return total
}

func optionalHoursThreshold(raw string) (*float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return nil, fmt.Errorf("%w: invalid overtime threshold", ErrInvalidDocument)
	}
	if value == 0 {
		return nil, nil
	}
	return &value, nil
}

func timeEntryEarningMultiplier(code string, profile *core.Record) int64 {
	switch code {
	case "overtime":
		return 15000
	case "overtime_double":
		return 20000
	case "stat_holiday":
		return 10000
	case timeEntryPayCodeBankedOvertime:
		if profile != nil {
			if raw := strings.TrimSpace(profile.GetString("banked_overtime_multiplier_bp")); raw != "" {
				if value, err := strconv.ParseInt(raw, 10, 64); err == nil && value > 0 {
					return value
				}
			}
		}
		return 15000
	default:
		return 10000
	}
}

func formatHours(hours float64) string {
	return strconv.FormatFloat(hours, 'f', 2, 64)
}
