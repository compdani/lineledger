package documents

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
)

// receiptClient reads one receipt/bill file. An empty error code and a nil
// extraction mean the model declined without a service failure.
type receiptClient interface {
	extract(ctx context.Context, data []byte, mime string) (*Extraction, string, error)
}

// transactionClassifier is the AI fallback for a vendor with no local history.
type transactionClassifier interface {
	classify(ctx context.Context, descriptions []string, accounts []ClassifierAccount) map[string]string
}

// ClassifierAccount is one chart-of-accounts code/name pair.
type ClassifierAccount struct {
	Code string
	Name string
}

type claudeReceiptClient struct {
	apiKey  string
	baseURL string
	model   string
	http    *http.Client
}

type claudeClassifier struct {
	apiKey  string
	baseURL string
	model   string
	http    *http.Client
}

type claudeToolRequest struct {
	Model      string          `json:"model"`
	MaxTokens  int             `json:"max_tokens"`
	System     string          `json:"system"`
	Messages   []claudeMessage `json:"messages"`
	Tools      []claudeTool    `json:"tools"`
	ToolChoice map[string]any  `json:"tool_choice"`
}

type claudeMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type claudeTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
}

type claudeResponse struct {
	Content []struct {
		Type  string         `json:"type"`
		Name  string         `json:"name"`
		Input map[string]any `json:"input"`
	} `json:"content"`
}

func (c *claudeReceiptClient) extract(ctx context.Context, data []byte, mime string) (*Extraction, string, error) {
	mime = strings.ToLower(strings.TrimSpace(mime))
	block, err := documentBlock(mime, data)
	if err != nil {
		return nil, "", err
	}
	input, code, err := callClaudeTool(ctx, c.http, c.apiKey, c.baseURL, c.model, claudeToolRequest{
		Model: c.model, MaxTokens: 8192, System: receiptSystemPrompt,
		Messages: []claudeMessage{{Role: "user", Content: []any{
			block,
			map[string]any{"type": "text", "text": "Extract the vendor, pre-tax subtotal, each tax line (e.g. sales tax), grand total, currency, transaction date and line items from this receipt or bill. Money is in major units (e.g. dollars)."},
		}}},
		Tools:      []claudeTool{{Name: "provide_receipt", Description: "Return the structured result.", InputSchema: receiptSchema}},
		ToolChoice: map[string]any{"type": "tool", "name": "provide_receipt"},
	})
	if err != nil {
		return nil, code, err
	}
	return receiptFromToolInput(input), code, nil
}

func documentBlock(mime string, data []byte) (map[string]any, error) {
	encoded := base64.StdEncoding.EncodeToString(data)
	if mime == "application/pdf" {
		return map[string]any{"type": "document", "source": map[string]any{
			"type": "base64", "media_type": "application/pdf", "data": encoded,
		}}, nil
	}
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return map[string]any{"type": "image", "source": map[string]any{
			"type": "base64", "media_type": mime, "data": encoded,
		}}, nil
	default:
		return nil, fmt.Errorf("unsupported OCR media type %q", mime)
	}
}

func callClaudeTool(ctx context.Context, client *http.Client, apiKey, baseURL, model string, payload claudeToolRequest) (map[string]any, string, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	request.Header.Set("x-api-key", apiKey)
	request.Header.Set("anthropic-version", "2023-06-01")
	request.Header.Set("content-type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return nil, "request_failed", err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
		return nil, fmt.Sprintf("http_%d", response.StatusCode), fmt.Errorf("Claude returned HTTP %d", response.StatusCode)
	}
	// Bound the response so a misbehaving endpoint cannot exhaust memory.
	raw, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return nil, "request_failed", err
	}
	var decoded claudeResponse
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, "", err
	}
	for _, block := range decoded.Content {
		if block.Type == "tool_use" && block.Name == payload.Tools[0].Name {
			return block.Input, "", nil
		}
	}
	return nil, "", nil
}

func receiptFromToolInput(input map[string]any) *Extraction {
	if input == nil {
		return nil
	}
	receipt := &Extraction{
		Vendor:    stringValue(input["vendor"]),
		Currency:  strings.ToUpper(stringValue(input["currency"])),
		Date:      stringValue(input["date"]),
		Taxes:     []ExtractionTax{},
		LineItems: []ExtractionLine{},
	}
	if subtotal, ok := numberToCents(input["subtotal"]); ok {
		receipt.SubtotalCents = &subtotal
	}
	if total, ok := numberToCents(input["total"]); ok {
		receipt.AmountCents = &total
	}
	if taxes, ok := input["taxes"].([]any); ok {
		for _, raw := range taxes {
			row, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			amount, ok := numberToCents(row["amount"])
			if !ok || amount == 0 {
				continue
			}
			tax := ExtractionTax{Label: stringValue(row["label"]), AmountCents: &amount}
			if rate, ok := numberToBasisPoints(row["rate"]); ok {
				tax.RateBP = &rate
			}
			receipt.Taxes = append(receipt.Taxes, tax)
		}
	}
	if lines, ok := input["line_items"].([]any); ok {
		for _, raw := range lines {
			row, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			line := ExtractionLine{Description: stringValue(row["description"])}
			if amount, ok := numberToCents(row["amount"]); ok {
				line.AmountCents = &amount
			}
			receipt.LineItems = append(receipt.LineItems, line)
		}
	}
	return receipt
}

func stringValue(value any) string {
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text)
	}
	return ""
}

func numberToCents(value any) (int64, bool) {
	switch number := value.(type) {
	case float64:
		return int64(roundHalfAway(number * 100)), true
	case json.Number:
		float, err := number.Float64()
		if err != nil {
			return 0, false
		}
		return int64(roundHalfAway(float * 100)), true
	case int64:
		return number * 100, true
	case int:
		return int64(number) * 100, true
	default:
		return 0, false
	}
}

func numberToBasisPoints(value any) (int64, bool) {
	switch number := value.(type) {
	case float64:
		return int64(roundHalfAway(number * 100)), true
	case json.Number:
		float, err := number.Float64()
		if err != nil {
			return 0, false
		}
		return int64(roundHalfAway(float * 100)), true
	case int64:
		return number * 100, true
	case int:
		return int64(number) * 100, true
	default:
		return 0, false
	}
}

func roundHalfAway(value float64) float64 {
	if value < 0 {
		return -roundHalfAway(-value)
	}
	return float64(int64(value + 0.5))
}

const receiptSystemPrompt = "You read a single receipt or vendor bill and return its structured fields. " +
	"vendor is the merchant/supplier name. subtotal is the pre-tax subtotal and total is the grand total actually " +
	"charged (tax included), both in the document's major currency units. taxes lists each distinct tax or levy " +
	"line printed on the document (e.g. sales tax) with its label as printed, its percent rate (e.g. 5 for 5%) and " +
	"its amount in major units. currency is the ISO 4217 code (e.g. USD). date is the transaction date as ISO " +
	"YYYY-MM-DD. line_items lists the individual purchased lines with a short description and the line amount in " +
	"major units. Do not invent values: omit any field you cannot read from the document."

var receiptSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"vendor":   map[string]any{"type": []string{"string", "null"}},
		"subtotal": map[string]any{"type": []string{"number", "null"}, "description": "pre-tax subtotal, major units"},
		"total":    map[string]any{"type": []string{"number", "null"}, "description": "grand total, tax included, major units"},
		"currency": map[string]any{"type": []string{"string", "null"}, "description": "ISO 4217, e.g. USD"},
		"date":     map[string]any{"type": []string{"string", "null"}, "description": "ISO YYYY-MM-DD"},
		"taxes": map[string]any{
			"type": "array", "description": "each distinct tax/levy line on the document",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"label":  map[string]any{"type": []string{"string", "null"}},
					"rate":   map[string]any{"type": []string{"number", "null"}},
					"amount": map[string]any{"type": []string{"number", "null"}},
				},
				"required": []string{},
			},
		},
		"line_items": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"description": map[string]any{"type": "string"},
					"amount":      map[string]any{"type": []string{"number", "null"}},
				},
				"required": []string{"description"},
			},
		},
	},
	"required": []string{},
}

func (c *claudeClassifier) classify(ctx context.Context, descriptions []string, accounts []ClassifierAccount) map[string]string {
	out := map[string]string{}
	descriptions = cleanStrings(descriptions)
	if len(descriptions) == 0 || len(accounts) == 0 {
		return out
	}
	validCodes := map[string]bool{}
	accountLines := make([]string, 0, len(accounts))
	for _, account := range accounts {
		validCodes[account.Code] = true
		accountLines = append(accountLines, "- "+account.Code+": "+account.Name)
	}
	numbered := make([]string, 0, len(descriptions))
	for index, description := range descriptions {
		numbered = append(numbered, fmt.Sprintf("%d. %s", index, description))
	}
	input, _, _ := callClaudeTool(ctx, c.http, c.apiKey, c.baseURL, c.model, claudeToolRequest{
		Model: c.model, MaxTokens: 8192, System: classifierSystemPrompt,
		Messages: []claudeMessage{{Role: "user", Content: "Accounts (choose one by its code):\n" +
			strings.Join(accountLines, "\n") + "\n\nTransactions to categorize (return the row number and the chosen account code):\n" +
			strings.Join(numbered, "\n")}},
		Tools:      []claudeTool{{Name: "classify_transactions", Description: "Return the structured result.", InputSchema: classifierSchema}},
		ToolChoice: map[string]any{"type": "tool", "name": "classify_transactions"},
	})
	for _, raw := range anySlice(input["classifications"]) {
		row, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		index, ok := row["index"].(float64)
		if !ok {
			continue
		}
		code := strings.TrimSpace(stringValue(row["account_code"]))
		if code == "" || !validCodes[code] || int(index) < 0 || int(index) >= len(descriptions) {
			continue
		}
		out[descriptions[int(index)]] = code
	}
	return out
}

func anySlice(value any) []any {
	if rows, ok := value.([]any); ok {
		return rows
	}
	return nil
}

func cleanStrings(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			out = append(out, value)
		}
	}
	return out
}

const classifierSystemPrompt = "You categorize bank and credit-card transactions and receipts for a US small business. " +
	"For each transaction, choose the single best-fitting account by its CODE from the provided chart of accounts only. " +
	"Use the merchant/description to infer the nature of the spend. Return null for the account code when no account is " +
	"a reasonable fit. Never invent a code that is not in the provided list."

var classifierSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"classifications": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"index":        map[string]any{"type": "integer"},
					"account_code": map[string]any{"type": []string{"string", "null"}},
				},
				"required": []string{"index"},
			},
		},
	},
	"required": []string{"classifications"},
}

// RunProcessInboxItem is Laravel's ProcessInboxItem for one item.
func (s *Service) RunProcessInboxItem(ctx context.Context, recordID string) (err error) {
	rec, err := s.app.FindRecordById(CollectionInboxItems, recordID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			s.markInboxFailed(recordID, "handler panicked")
			err = errors.New("inbox processor panicked")
		}
	}()
	if rec.GetString("deleted_at") != "" {
		return nil
	}
	company, err := s.app.FindRecordById("companies", rec.GetString("company"))
	if err != nil {
		return err
	}
	// Only an item still waiting is read. A reviewer may already have promoted or
	// dismissed it.
	claimed, err := s.app.NonconcurrentDB().NewQuery(
		"UPDATE `inbox_items` SET `status` = 'processing' WHERE `id` = {:id} AND `status` IN ('pending', 'processing', 'failed')").
		Bind(dbx.Params{"id": recordID}).Execute()
	if err != nil {
		return err
	}
	if n, err := claimed.RowsAffected(); err != nil || n == 0 {
		return err
	}

	extracted, extractionFailed, ocrErr := s.readInboxDocument(ctx, company, rec)
	if ocrErr != "" {
		if err := s.markInboxFailed(recordID, ocrErr); err != nil {
			return err
		}
		return nil
	}
	if extracted != nil {
		s.applyReceiptTaxes(company.Id, extracted)
		s.applySuggestions(company.Id, rec, extracted)
		s.resolveCategory(company, rec, extracted)
		rec.Set("extracted", extracted)
	}
	return s.app.RunInTransaction(func(tx core.App) error {
		current, err := tx.FindRecordById(CollectionInboxItems, recordID)
		if err != nil {
			return err
		}
		if current.GetString("status") != "processing" {
			// Promoted or dismissed while the document was being read.
			return nil
		}
		for _, field := range []string{"suggested_contact", "suggested_document_type"} {
			current.Set(field, rec.Get(field))
		}
		if extracted != nil {
			current.Set("extracted", extracted)
		}
		rec := current
		rec.Set("status", "needs_review")
		if strings.TrimSpace(rec.GetString("suggested_document_type")) == "" {
			rec.Set("suggested_document_type", DocumentTypeBill)
		}
		if extractionFailed == "" {
			rec.Set("ocr_error", "")
		} else {
			rec.Set("ocr_error", extractionFailed)
		}
		return tx.Save(rec)
	})
}

func (s *Service) markInboxFailed(recordID, message string) error {
	rec, err := s.app.FindRecordById(CollectionInboxItems, recordID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if rec.GetString("status") != "processing" {
		return nil
	}
	rec.Set("status", "failed")
	rec.Set("ocr_error", truncateRunes(message, 1000))
	if err := s.app.Save(rec); err != nil {
		return err
	}
	if company, err := s.app.FindRecordById("companies", rec.GetString("company")); err == nil {
		_ = audit.Append(s.app, audit.Event{
			CompanyID: company.Id, ActorCollection: "system", Action: "inbox_item.failed",
			ResourceType: "inbox_item", ResourceID: rec.Id, OccurredAt: s.now(),
			Payload: map[string]any{"public_id": rec.GetFloat("public_id"), "error": truncateRunes(message, 250)},
		})
	}
	return nil
}

func (s *Service) readInboxDocument(ctx context.Context, company *core.Record, item *core.Record) (*Extraction, string, string) {
	if s.ocr == nil || !CompanyOcrEnabled(company) {
		return nil, "", ""
	}
	attachmentID := item.GetString("attachment")
	if attachmentID == "" {
		return nil, "", ""
	}
	attachment, err := s.app.FindRecordById(CollectionAttachments, attachmentID)
	if err != nil {
		return nil, "", ""
	}
	name := attachment.GetString("file")
	if name == "" || strings.ContainsAny(name, "/\\") {
		return nil, "", ""
	}
	fsys, err := s.app.NewFilesystem()
	if err != nil {
		return nil, "", "storage_unavailable"
	}
	defer fsys.Close()
	reader, err := fsys.GetReader(attachment.BaseFilesPath() + "/" + name)
	if err != nil {
		return nil, "", "storage_unavailable"
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, s.config.MaxBytes+1))
	if err != nil {
		return nil, "", "read_failed"
	}
	if int64(len(data)) > s.config.MaxBytes {
		return nil, "", "file_too_large"
	}
	mime := strings.ToLower(strings.TrimSpace(item.GetString("mime")))
	if mime == "" {
		mime = strings.ToLower(strings.TrimSpace(attachment.GetString("mime_type")))
	}
	ocrCtx, cancel := context.WithTimeout(ctx, s.config.OCR.Timeout)
	defer cancel()
	extracted, failure, err := s.ocr.extract(ocrCtx, data, mime)
	if err != nil {
		if failure == "" {
			failure = "request_failed"
		}
		return nil, failure, ""
	}
	return extracted, failure, ""
}

func (s *Service) applyReceiptTaxes(companyID string, extracted *Extraction) {
	if extracted == nil || len(extracted.Taxes) == 0 {
		return
	}
	codes, err := s.app.FindRecordsByFilter("tax_codes",
		"company = {:company} && is_active = true",
		"code", 500, 0, dbx.Params{"company": companyID})
	if err != nil {
		return
	}
	type candidate struct {
		publicID int64
		code     string
		rateBP   int64
	}
	recoverable := make([]candidate, 0, len(codes))
	for _, code := range codes {
		if !code.GetBool("is_recoverable") {
			continue
		}
		appliesTo := strings.TrimSpace(code.GetString("applies_to"))
		if appliesTo != "" && appliesTo != "purchase_only" && appliesTo != "both" {
			continue
		}
		recoverable = append(recoverable, candidate{
			publicID: int64(code.GetFloat("public_id")),
			code:     strings.ToUpper(strings.TrimSpace(code.GetString("code"))),
			rateBP:   rateBasisPoints(code.GetString("rate")),
		})
	}
	sort.SliceStable(recoverable, func(i, j int) bool { return recoverable[i].publicID < recoverable[j].publicID })
	for index := range extracted.Taxes {
		tax := &extracted.Taxes[index]
		var matched *int64
		if tax.RateBP != nil && *tax.RateBP > 0 {
			for _, code := range recoverable {
				if code.rateBP == *tax.RateBP {
					id := code.publicID
					matched = &id
					break
				}
			}
		}
		if matched == nil {
			label := strings.ToUpper(strings.TrimSpace(tax.Label))
			if label != "" {
				for _, code := range recoverable {
					if code.code != "" && (code.code == label || strings.Contains(label, code.code) || strings.Contains(code.code, label)) {
						id := code.publicID
						matched = &id
						break
					}
				}
			}
		}
		tax.TaxCodeID = matched
	}
}

func (s *Service) applySuggestions(companyID string, item *core.Record, extracted *Extraction) {
	vendor := strings.TrimSpace(extracted.Vendor)
	if vendor != "" {
		contacts, err := s.app.FindRecordsByFilter("contacts",
			"company = {:company} && is_active = true && deleted_at = '' && "+
				"(display_name ~ {:vendor} || company_name ~ {:vendor})",
			"", 100, 0, dbx.Params{"company": companyID, "vendor": vendor})
		if err == nil {
			sort.SliceStable(contacts, func(i, j int) bool {
				if contacts[i].GetBool("is_vendor") != contacts[j].GetBool("is_vendor") {
					return contacts[i].GetBool("is_vendor")
				}
				return contacts[i].GetFloat("public_id") < contacts[j].GetFloat("public_id")
			})
			if len(contacts) > 0 {
				item.Set("suggested_contact", contacts[0].Id)
			}
		}
	}
	item.Set("suggested_document_type", DocumentTypeBill)
}

func (s *Service) resolveCategory(company *core.Record, item *core.Record, extracted *Extraction) {
	if extracted == nil {
		return
	}
	var contactID *int64
	if contactRecID := item.GetString("suggested_contact"); contactRecID != "" {
		if contact, err := s.app.FindRecordById("contacts", contactRecID); err == nil {
			value := int64(contact.GetFloat("public_id"))
			contactID = &value
		}
	}
	if suggestion := s.suggestAccount(company.Id, contactID, extracted.Vendor); suggestion != nil && suggestion.accountID != nil {
		extracted.SuggestedAccountID = suggestion.accountID
		extracted.SuggestedAccountReason = suggestion.reason
		return
	}
	if s.classify == nil || !CompanyOcrEnabled(company) || strings.TrimSpace(extracted.Vendor) == "" {
		return
	}
	accounts, err := s.app.FindRecordsByFilter("accounts",
		"company = {:company} && is_active = true && deleted_at = ''",
		"code", 500, 0, dbx.Params{"company": company.Id})
	if err != nil {
		return
	}
	classifierAccounts := make([]ClassifierAccount, 0, len(accounts))
	for _, account := range accounts {
		if !selectableItemAccount(account) {
			continue
		}
		classifierAccounts = append(classifierAccounts, ClassifierAccount{
			Code: account.GetString("code"), Name: account.GetString("name"),
		})
	}
	if len(classifierAccounts) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.config.OCR.Timeout)
	defer cancel()
	choices := s.classify.classify(ctx, []string{extracted.Vendor}, classifierAccounts)
	code := choices[extracted.Vendor]
	if code == "" {
		return
	}
	for _, account := range accounts {
		if account.GetString("code") == code {
			value := int64(account.GetFloat("public_id"))
			extracted.SuggestedAccountID = &value
			extracted.SuggestedAccountReason = "Suggested by AI — please confirm."
			return
		}
	}
}

func truncateRunes(value string, maxLength int) string {
	runes := []rune(value)
	if len(runes) <= maxLength {
		return value
	}
	return string(runes[:maxLength])
}
