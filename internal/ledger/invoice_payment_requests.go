package ledger

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/access"
)

// CollectionInvoicePaymentRequests is Laravel's invoice_payment_requests
// milestone layer over the invoice's single AR balance.
const CollectionInvoicePaymentRequests = access.CollectionInvoicePaymentRequests

// InvoicePaymentRequestInput is one milestone submitted by the invoice page.
// Type "percent" resolves Percent against the invoice total; "fixed" uses
// AmountCents. Status is requested (default) or cancelled.
type InvoicePaymentRequestInput struct {
	Label       string `json:"label"`
	Type        string `json:"type"`
	Percent     string `json:"percent,omitempty"`
	AmountCents Cents  `json:"amount_cents,omitempty"`
	DueDate     string `json:"due_date,omitempty"`
	Status      string `json:"status,omitempty"`
}

// InvoicePaymentRequestResult is one stored milestone with its derived status.
// Paid is never stored: PaymentRequestScheduleStatus derives it from the
// invoice's cumulative settled amount.
type InvoicePaymentRequestResult struct {
	ID          int64  `json:"id"`
	Label       string `json:"label"`
	RequestType string `json:"request_type"`
	Percent     string `json:"percent,omitempty"`
	AmountCents Cents  `json:"amount_cents"`
	DueDate     string `json:"due_date,omitempty"`
	Status      string `json:"status"`
	SortOrder   int    `json:"sort_order"`
}

// InvoicePaymentSchedule is the invoice's requested milestones in display
// order plus the next outstanding amount, if any.
type InvoicePaymentSchedule struct {
	Requests           []InvoicePaymentRequestResult `json:"requests"`
	NextDueAmountCents *Cents                        `json:"next_due_amount_cents,omitempty"`
}

// SaveInvoicePaymentRequests replaces an invoice's milestone schedule inside
// one transaction, resolving percentages to cents and folding a rounding
// remainder into the last row when the schedule covers the whole invoice.
// Milestones never post: they are a tracking layer over AR.
func (s *Service) SaveInvoicePaymentRequests(ctx context.Context, actor *access.Principal, companyID string, invoicePublicID int64, inputs []InvoicePaymentRequestInput) (InvoicePaymentSchedule, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return InvoicePaymentSchedule{}, access.ErrInvalidActor
	}
	var out InvoicePaymentSchedule
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, salesARAuthOptions)
		if err != nil {
			return err
		}
		inv, err := findCompanyRecordByPublicID(txApp, CollectionInvoices, tenant.Company.Id, invoicePublicID)
		if err != nil {
			return err
		}
		rows, err := resolveInvoicePaymentRequests(int64(inv.GetFloat("total_cents")), inputs)
		if err != nil {
			return err
		}
		col, err := txApp.FindCollectionByNameOrId(CollectionInvoicePaymentRequests)
		if err != nil {
			return err
		}
		if _, err := txApp.DB().NewQuery("UPDATE " + CollectionInvoicePaymentRequests + " SET deleted_at = {:now} WHERE company = {:company} AND invoice = {:invoice} AND (deleted_at = '' OR deleted_at IS NULL)").
			Bind(dbx.Params{"now": time.Now().UTC().Format(types.DefaultDateLayout), "company": tenant.Company.Id, "invoice": inv.Id}).Execute(); err != nil {
			return fmt.Errorf("clear invoice payment requests: %w", err)
		}
		for index, row := range rows {
			publicID, err := NextSequence(txApp, "invoice_payment_requests.public_id")
			if err != nil {
				return err
			}
			rec := core.NewRecord(col)
			rec.Set("public_id", publicID)
			rec.Set("company", tenant.Company.Id)
			rec.Set("invoice", inv.Id)
			rec.Set("label", row.label)
			rec.Set("request_type", row.requestType)
			rec.Set("percent", row.percent)
			rec.Set("amount_cents", int64(row.amountCents))
			rec.Set("due_date", row.dueDate)
			rec.Set("status", row.status)
			rec.Set("sort_order", index)
			if err := txApp.Save(rec); err != nil {
				return fmt.Errorf("save invoice payment request: %w", err)
			}
		}
		out, err = loadInvoicePaymentSchedule(txApp, tenant.Company.Id, inv)
		return err
	})
	if txErr != nil {
		return InvoicePaymentSchedule{}, txErr
	}
	return out, nil
}

type resolvedPaymentRequest struct {
	label       string
	requestType string
	percent     string
	amountCents Cents
	dueDate     string
	status      string
}

// resolveInvoicePaymentRequests mirrors SaveInvoicePaymentRequests::resolve.
func resolveInvoicePaymentRequests(total int64, inputs []InvoicePaymentRequestInput) ([]resolvedPaymentRequest, error) {
	rows := make([]resolvedPaymentRequest, 0, len(inputs))
	var sum int64
	var percentSum float64
	for _, input := range inputs {
		requestType := strings.TrimSpace(input.Type)
		if requestType != "percent" && requestType != "fixed" {
			return nil, fmt.Errorf("%w: a milestone type must be percent or fixed", ErrInvalidDocument)
		}
		var cents Cents
		percentText := ""
		if requestType == "percent" {
			raw := strings.TrimSpace(input.Percent)
			if raw == "" {
				return nil, fmt.Errorf("%w: a milestone percentage must be between 0 and 100.", ErrInvalidDocument)
			}
			percent, err := strconv.ParseFloat(raw, 64)
			if err != nil || math.IsNaN(percent) || math.IsInf(percent, 0) || percent < 0 || percent > 100 {
				return nil, fmt.Errorf("%w: a milestone percentage must be between 0 and 100.", ErrInvalidDocument)
			}
			percentSum += percent
			cents = Cents(math.Round(float64(total) * percent / 100))
			// Laravel stores decimal(7,4); normalize so scientific input and
			// extra decimals cannot fail the collection's text pattern later.
			percent = math.Round(percent*10000) / 10000
			percentText = strconv.FormatFloat(percent, 'f', -1, 64)
		} else {
			cents = input.AmountCents
		}
		if cents < 0 || int64(cents) > MaxSafeCents {
			return nil, fmt.Errorf("%w: a milestone amount cannot be negative.", ErrInvalidDocument)
		}
		if int64(cents) > math.MaxInt64-sum {
			return nil, fmt.Errorf("%w: milestone payment requests overflow the invoice total.", ErrInvalidDocument)
		}
		sum += int64(cents)
		dueDate := strings.TrimSpace(input.DueDate)
		if dueDate != "" {
			if _, err := ParseDateOnly(dueDate); err != nil {
				return nil, fmt.Errorf("%w: a milestone due date must be a date", ErrInvalidDocument)
			}
		}
		status := strings.TrimSpace(input.Status)
		if status == "" {
			status = "requested"
		}
		if status != "requested" && status != "cancelled" {
			return nil, fmt.Errorf("%w: a milestone status must be requested or cancelled", ErrInvalidDocument)
		}
		label := strings.TrimSpace(input.Label)
		if utf8.RuneCountInString(label) > 255 {
			return nil, fmt.Errorf("%w: a milestone label must be at most 255 characters", ErrInvalidDocument)
		}
		rows = append(rows, resolvedPaymentRequest{
			label: label, requestType: requestType, percent: percentText, amountCents: cents,
			dueDate: dueDate, status: status,
		})
	}
	// When the schedule covers the whole invoice, fold the rounding remainder
	// into the last milestone so the rows foot to the total exactly.
	if len(rows) > 0 && (percentSum == 100.0 || sum == total) && sum != total {
		last := len(rows) - 1
		rows[last].amountCents += Cents(total - sum)
		sum = total
	}
	if sum > total {
		return nil, fmt.Errorf("%w: Milestone payment requests cannot exceed the invoice total.", ErrInvalidDocument)
	}
	return rows, nil
}

// loadInvoicePaymentSchedule reads the live milestones and derives each status
// from the invoice's settled amount, in display order.
func loadInvoicePaymentSchedule(txApp core.App, companyID string, inv *core.Record) (InvoicePaymentSchedule, error) {
	schedule := InvoicePaymentSchedule{Requests: []InvoicePaymentRequestResult{}}
	rows, err := txApp.FindRecordsByFilter(
		CollectionInvoicePaymentRequests,
		"company = {:company} && invoice = {:invoice} && deleted_at = ''",
		"sort_order,id", 0, 0,
		dbx.Params{"company": companyID, "invoice": inv.Id},
	)
	if err != nil {
		return schedule, err
	}
	settled := inv.GetInt64("amount_paid_cents") + inv.GetInt64("reconciled_cents")
	var running int64
	for _, rec := range rows {
		stored := rec.GetString("status")
		cancelled := stored == "cancelled"
		amount := rec.GetInt64("amount_cents")
		if !cancelled {
			running += amount
		}
		status := "requested"
		switch {
		case cancelled:
			status = "cancelled"
		case running <= settled:
			status = "paid"
		}
		row := InvoicePaymentRequestResult{
			ID:          rec.GetInt64("public_id"),
			Label:       rec.GetString("label"),
			RequestType: rec.GetString("request_type"),
			Percent:     rec.GetString("percent"),
			AmountCents: Cents(amount),
			DueDate:     rec.GetString("due_date"),
			Status:      status,
			SortOrder:   rec.GetInt("sort_order"),
		}
		if status == "requested" && schedule.NextDueAmountCents == nil {
			next := Cents(amount)
			schedule.NextDueAmountCents = &next
		}
		schedule.Requests = append(schedule.Requests, row)
	}
	return schedule, nil
}

// InvoicePaymentScheduleFor reads one invoice's schedule for a staff detail
// route. Authorization already happened in the caller.
func InvoicePaymentScheduleFor(app core.App, inv *core.Record) (InvoicePaymentSchedule, error) {
	return loadInvoicePaymentSchedule(app, inv.GetString("company"), inv)
}
