package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"

	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/documents"
)

const inboundEmailPath = "/inbound-email/{token}"

// RegisterInboundEmailRoutes mounts the provider webhook at Laravel's public
// path. Authentication is the per-company routing token plus the HMAC-SHA256
// signature over the exact raw body; there is no session or CSRF.
func RegisterInboundEmailRoutes(r *router.Router[*core.RequestEvent], service *documents.Service) {
	limiter := newMinuteLimiter(service.Config().InboundPerMinute)
	r.POST(inboundEmailPath, func(e *core.RequestEvent) error {
		return handleInboundEmail(e, service, limiter)
	})
}

type inboundAttachment struct {
	name    string
	content string
}

func handleInboundEmail(e *core.RequestEvent, service *documents.Service, limiter *cspReportLimiter) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	// This endpoint never returns anything a caller can use to enumerate tenants
	// beyond the 404/403 distinctions Laravel already makes.
	if limiter != nil && !limiter.allow(e.RealIP(), time.Now()) {
		return e.JSON(http.StatusTooManyRequests, map[string]any{"message": "Too many requests."})
	}

	company, err := e.App.FindFirstRecordByFilter("companies",
		"inbound_email_token = {:token} && inbound_email_token != '' && inbound_email_enabled = true && active = true && deleted_at = ''",
		dbx.Params{"token": strings.TrimSpace(e.Request.PathValue("token"))})
	if err != nil || company == nil {
		return e.NotFoundError("The requested endpoint wasn't found.", nil)
	}
	secret := service.InboundSecret()
	if secret == "" {
		return e.NotFoundError("The requested endpoint wasn't found.", nil)
	}

	limit := service.Config().InboundMaxBytes
	raw, err := io.ReadAll(io.LimitReader(e.Request.Body, limit+1))
	if err != nil {
		return e.BadRequestError("The inbound message could not be read.", err)
	}
	if int64(len(raw)) > limit {
		return e.JSON(http.StatusRequestEntityTooLarge, map[string]any{"message": "The inbound message is too large."})
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(raw)
	expected := hex.EncodeToString(mac.Sum(nil))
	provided := strings.TrimSpace(e.Request.Header.Get("X-Inbound-Signature"))
	if provided == "" || !hmac.Equal([]byte(expected), []byte(provided)) {
		return e.ForbiddenError("Invalid signature.", nil)
	}

	var payload struct {
		From             string           `json:"From"`
		LowerFrom        string           `json:"from"`
		Attachments      []map[string]any `json:"Attachments"`
		LowerAttachments []map[string]any `json:"attachments"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return e.BadRequestError("The inbound message is not valid JSON.", err)
	}
	fromEmail := extractSenderEmail(firstNonEmpty(payload.From, payload.LowerFrom))
	sender := (*core.Record)(nil)
	if fromEmail != "" {
		if user, findErr := e.App.FindAuthRecordByEmail(auth.CollectionUsers, fromEmail); findErr == nil && auth.IsStaffEligible(user) {
			member, memberErr := e.App.FindFirstRecordByFilter("company_members",
				"company = {:company} && user = {:user} && active = true && revoked_at = ''",
				dbx.Params{"company": company.Id, "user": user.Id})
			if memberErr == nil && member.GetString("company") == company.Id {
				sender = user
			}
		}
	}
	if sender == nil {
		e.App.Logger().Warn("Inbound email rejected: sender is not an active member of the company",
			"company", company.Id, "from", fromEmail)
		return e.ForbiddenError("Sender is not a recognized member of this organization.", nil)
	}

	rows := payload.Attachments
	if len(rows) == 0 {
		rows = payload.LowerAttachments
	}
	if len(rows) > service.Config().InboundAttachments {
		return e.JSON(http.StatusRequestEntityTooLarge, map[string]any{"message": "The inbound message has too many attachments."})
	}
	files := make([]documents.StageInput, 0, len(rows))
	for _, row := range rows {
		name := documents.SanitizeFilename(firstNonEmpty(stringValue(row["Name"]), stringValue(row["name"]), "attachment"), "attachment")
		extension := lowerExtension(name)
		allowed := false
		for _, candidate := range service.Config().AllowedExtensions {
			if strings.EqualFold(candidate, extension) {
				allowed = true
				break
			}
		}
		if !allowed {
			continue
		}
		content := firstNonEmpty(stringValue(row["Content"]), stringValue(row["content"]))
		if content == "" {
			continue
		}
		decoded, decodeErr := base64.StdEncoding.DecodeString(content)
		if decodeErr != nil {
			decoded, decodeErr = base64.RawStdEncoding.DecodeString(strings.TrimRight(content, "="))
		}
		if decodeErr != nil || len(decoded) == 0 {
			continue
		}
		if int64(len(decoded)) > service.Config().MaxBytes {
			return e.JSON(http.StatusRequestEntityTooLarge, map[string]any{"message": "An attachment is too large."})
		}
		if _, sniffErr := documents.SniffMIME(extension, decoded); sniffErr != nil {
			// A renamed HTML/SVG/executable is never staged.
			continue
		}
		files = append(files, documents.StageInput{
			Source: "email", Filename: name, Data: decoded,
			SenderEmail: fromEmail, ActorUserID: sender.Id,
		})
	}

	staged := 0
	err = e.App.RunInTransaction(func(tx core.App) error {
		staged = 0
		col, err := tx.FindCollectionByNameOrId(documents.CollectionInboundReceipts)
		if err != nil {
			return err
		}
		receipt := core.NewRecord(col)
		receipt.Set("company", company.Id)
		receipt.Set("signature_hash", expected)
		receipt.Set("sender_email", fromEmail)
		receipt.Set("staged_count", len(files))
		receipt.Set("received_at", time.Now().UTC())
		if err := tx.Save(receipt); err != nil {
			if strings.Contains(strings.ToUpper(err.Error()), "UNIQUE") {
				return nil
			}
			return err
		}
		for _, file := range files {
			if _, err := service.StageInTx(tx, company.Id, file); err != nil {
				var validation *documents.ValidationError
				if errors.As(err, &validation) {
					continue
				}
				return err
			}
			staged++
		}
		receipt.Set("staged_count", staged)
		return tx.Save(receipt)
	})
	if err != nil {
		return e.InternalServerError("The inbound message could not be processed.", err)
	}
	// A replay is acknowledged exactly like a first delivery and changes nothing.
	return e.JSON(http.StatusOK, map[string]any{"received": true, "staged": staged})
}

func extractSenderEmail(value string) string {
	value = strings.TrimSpace(value)
	if start := strings.LastIndex(value, "<"); start >= 0 {
		if end := strings.Index(value[start+1:], ">"); end >= 0 {
			value = value[start+1 : start+1+end]
		}
	}
	return strings.ToLower(strings.TrimSpace(value))
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func stringValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func lowerExtension(name string) string {
	if index := strings.LastIndex(name, "."); index >= 0 && index < len(name)-1 {
		return strings.ToLower(name[index+1:])
	}
	return ""
}
