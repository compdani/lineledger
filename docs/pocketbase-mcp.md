# Connect an MCP client to PocketBase LineLedger

Set the PocketBase public application URL to the HTTPS origin clients use. The reverse proxy must preserve the public Host. Use that same origin when building connector URLs.

| Server | API-key URL | OAuth URL |
| --- | --- | --- |
| Business Q&A | `/mcp/business` | `/mcp/business/{company}` |
| Business Actions | `/mcp/business-actions` | `/mcp/business-actions/{company}` |

Replace `{company}` with the company slug. For an API-key connection, issue a company key through the [staff API](api-v1.md#pocketbase-candidate) and configure the client's `Authorization: Bearer` header. Grant only the abilities the client needs. The Business Q&A route exposes 20 read tools, six reference resources and four prompts.

For Claude, add a custom connector using the company-scoped OAuth URL. Sign in to LineLedger when prompted and review the client, company, callback domain and requested access before approving. Approving asks for your password unless you confirmed it in this session within the last three hours. Other clients can use the same URL if they support Streamable HTTP, resource indicators, public client registration and authorization code with S256 PKCE. The resource indicator is the full company-scoped MCP URL, including its origin. Each OAuth connection is bound to one company and one server.

The authorization server publishes discovery at `/.well-known/oauth-authorization-server`. Resource metadata is at `/.well-known/oauth-protected-resource` followed by the MCP path. Public clients register at `/oauth/register` with `token_endpoint_auth_method=none`. The default redirect origins are `https://claude.ai` and `https://claude.com`. To use another connector, set `MCP_REDIRECT_DOMAINS` to a comma-separated list of trusted origins. The server compares the registered redirect URI exactly during authorization and code exchange. Host the callback on an origin separate from LineLedger so the application's ordinary website logs cannot record the authorization code.

Access tokens expire after 15 minutes. Refresh tokens rotate on each exchange and expire after 30 days if unused. Reusing a rotated refresh token invalidates its grant. Staff can revoke an app from **Profile → Manage authorized apps** or clients can use `/oauth/revoke`. Existing Passport credentials must be reauthorized with the Go connector.

Business Actions requires both `MCP_WRITE_ENABLED=true` at the server and **AI assistant writes** in the owner's company settings. The assistant must show the proposal preview and obtain explicit approval before confirming. Proposals expire after 24 hours. Repeating a successful confirmation with the same credential returns the stored result.

Complete an authorization, refresh, and revocation cycle with each supported connector in staging before enabling it in production.
