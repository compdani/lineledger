package access

import (
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/audit"
)

// AuditRequestDetails carries descriptive metadata only.
func AuditRequestDetails(e *core.RequestEvent) audit.RequestDetails {
	if e == nil || e.Request == nil {
		return audit.RequestDetails{}
	}
	agent := []rune(strings.ToValidUTF8(e.Request.UserAgent(), "\uFFFD"))
	if len(agent) > 512 {
		agent = agent[:512]
	}
	return audit.RequestDetails{ActorIP: e.RealIP(), ActorUserAgent: string(agent)}
}

func (p *Principal) SetAuditRequest(e *core.RequestEvent) {
	p.AuditRequest = AuditRequestDetails(e)
	if p.Kind == ActorAPIKey {
		p.AuditRequest.APIKeyID = p.ActorID
	}
}
