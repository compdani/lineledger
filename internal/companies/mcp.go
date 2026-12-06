package companies

import (
	"os"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

func MCPWritesOperatorEnabled() bool {
	enabled, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv("MCP_WRITE_ENABLED")))
	return enabled
}

func CompanyMCPWritesEnabled(company *core.Record) bool {
	settings := companySettings(company)
	mcp, _ := settings["mcp"].(map[string]any)
	enabled, _ := mcp["agentic_writes"].(bool)
	return enabled
}
