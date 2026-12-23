package httpauth

import (
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func when(methods ...string) *registry.Condition {
	return &registry.Condition{Property: "method", Values: methods}
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("http-auth", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "http-auth",
		Type:        "http-auth",
		Name:        "HTTP Access",
		Description: "Who may call an HTTP or WebSocket endpoint",
		Category:    "config",
		Inputs:      []registry.Port{},
		Outputs:     []registry.Port{},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"method": {Type: "string", Default: MethodAPIKey, Label: "Access with", Order: 1, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: MethodAPIKey, Label: "API key"},
					{Value: MethodBasic, Label: "User name and password"},
					{Value: MethodBearer, Label: "Bearer token (fixed)"},
					{Value: MethodJWT, Label: "JWT of a login service"},
					{Value: MethodJWTKey, Label: "JWT checked with a key"},
					{Value: MethodHMAC, Label: "Signature (webhooks)"},
					{Value: MethodCert, Label: "Client certificate"},
					{Value: MethodNone, Label: "Nothing (open)"},
				}},
				"users":           {Type: "string", Default: "", Label: "Users", Placeholder: "name:password, one per line", Order: 2, Widget: registry.WidgetCredential, Multiline: true, VisibleWhen: when(MethodBasic)},
				"keys":            {Type: "string", Default: "", Label: "Keys", Placeholder: "name:key, one per line", Order: 3, Widget: registry.WidgetCredential, Multiline: true, VisibleWhen: when(MethodAPIKey, MethodBearer), Description: "At least 16 characters each"},
				"header":          {Type: "string", Default: "X-API-Key", Label: "Header", Order: 4, Widget: registry.WidgetText, VisibleWhen: when(MethodAPIKey)},
				"issuer":          {Type: "string", Default: "", Label: "Issuer", Placeholder: "https://login.example/realms/plant", Order: 5, Widget: registry.WidgetText, VisibleWhen: when(MethodJWT, MethodJWTKey), Description: "Must equal the token's iss"},
				"jwksUrl":         {Type: "string", Default: "", Label: "Address of the keys (JWKS)", Placeholder: "asked from the issuer", Order: 6, Widget: registry.WidgetText, VisibleWhen: when(MethodJWT)},
				"jwtKey":          {Type: "string", Default: "", Label: "Public key (PEM) or shared secret", Order: 7, Widget: registry.WidgetCredential, Multiline: true, VisibleWhen: when(MethodJWTKey)},
				"audience":        {Type: "string", Default: "", Label: "Audience", Order: 8, Widget: registry.WidgetText, VisibleWhen: when(MethodJWT, MethodJWTKey), Description: "Empty accepts tokens made for other services"},
				"secret":          {Type: "string", Default: "", Label: "Shared secret", Order: 9, Widget: registry.WidgetCredential, VisibleWhen: when(MethodHMAC), Description: "At least 16 characters"},
				"signatureHeader": {Type: "string", Default: "X-Signature", Label: "Signature header", Order: 10, Widget: registry.WidgetText, VisibleWhen: when(MethodHMAC)},
				"algorithm": {Type: "string", Default: "sha256", Label: "Algorithm", Order: 11, Widget: registry.WidgetSelect, VisibleWhen: when(MethodHMAC),
					Options: []registry.Option{{Value: "sha256", Label: "SHA-256"}, {Value: "sha512", Label: "SHA-512"}, {Value: "sha1", Label: "SHA-1"}}},
				"signedContent": {Type: "string", Default: signedBody, Label: "Signature covers", Order: 12, Widget: registry.WidgetSelect, VisibleWhen: when(MethodHMAC),
					Options: []registry.Option{{Value: signedBody, Label: "Body"}, {Value: signedRequest, Label: "Method, address and body"}}},
				"timestampHeader": {Type: "string", Default: "", Label: "Timestamp header", Placeholder: "X-Timestamp", Order: 13, Widget: registry.WidgetText, VisibleWhen: when(MethodHMAC), Description: "Signed first: <timestamp>.<body>"},
				"tolerance":       {Type: "number", Default: float64(300), Min: base.FloatPtr(1), Label: "Oldest timestamp", Order: 14, Widget: registry.WidgetDuration, Unit: "s", VisibleWhen: when(MethodHMAC)},
				"names":           {Type: "array", Default: []interface{}{}, Label: "Accepted certificates", Placeholder: "press-07", Order: 15, Widget: registry.WidgetStringList, VisibleWhen: when(MethodCert), Description: "By name; empty: every one of the CA"},
				"roles": {Type: "array", Default: []interface{}{}, Label: "Roles", Order: 16, Widget: registry.WidgetList, VisibleWhen: when(MethodBasic, MethodAPIKey, MethodBearer, MethodCert), Items: &registry.Schema{
					Properties: map[string]registry.Property{
						"name":  {Type: "string", Default: "", Label: "Name", Order: 1, Widget: registry.WidgetText, Placeholder: "erp"},
						"roles": {Type: "string", Default: "", Label: "Roles", Order: 2, Widget: registry.WidgetText, Placeholder: "orders:write"},
					},
				}},
				"addresses": {Type: "array", Default: []interface{}{}, Label: "Allowed addresses", Placeholder: "10.0.0.0/24", Group: "Limits", Order: 17, Widget: registry.WidgetStringList, Description: "Empty: from everywhere"},
				"rateLimit": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Label: "Requests per second", Group: "Limits", Order: 18, Widget: registry.WidgetNumber, Description: "Per caller; 0 = no limit"},
			},
			Required: []string{"method"},
		},
		Help: helpText,
		Icon: "lock",
		Tags: []string{"config", "http", "auth", "security", "password", "api key", "token", "jwt", "oidc", "hmac", "webhook", "mtls", "certificate"},
	})
	if err != nil {
		panic(err)
	}
}

const helpText = `**Who may call an endpoint.** ` + "`http in` and `websocket-listener`" + ` nodes choose a profile; several can share one. Requests are checked before they reach the flow. An endpoint without a profile, or with *Nothing (open)*, stays closed unless the server's administrator allows its path (` + "`httpNodes.allowAnonymous`" + `).

The flow gets ` + "`msg.auth`" + ` with ` + "`method`, `subject`, `scopes` and `claims`" + `; passwords, keys and tokens are taken out of ` + "`msg.req.headers`" + `.

- **API key**, **Bearer token**: one ` + "`name:key`" + ` per line. To replace a key without a gap, add the new one, switch the callers, then remove the old one.
- **User name and password**: one ` + "`name:password`" + ` per line. After ten wrong passwords for a user the client has to wait.
- **JWT of a login service**: Keycloak, Microsoft Entra ID, Auth0 and others. The issuer's address is enough to find its keys. Set the audience, otherwise tokens the service made for other applications work here too. Roles come from ` + "`scope`, `scp`, `roles` and `realm_access.roles`" + `.
- **JWT checked with a key**: a public key or certificate as PEM text, or a shared secret of at least 32 characters.
- **Signature**: webhooks that sign their body (HMAC, hex or base64). Without a timestamp a recorded request can be sent again; use one if the sender offers it. A signed body fits every endpoint of the profile, and the query is not covered: give each endpoint its own profile, or let your own senders sign *Method, address and body*, ` + "`[<timestamp>.]<METHOD> <path?query>`" + `, a line feed and the body.
- **Client certificate**: needs an ` + "`http-listener`" + ` with TLS and client certificates.

Passwords and keys travel readable without TLS; use an ` + "`http-listener`" + ` with TLS outside a closed network. Browsers add passwords and certificates also to requests of other websites; such pages are refused unless the listener names them. A flow behind a ` + "`GET`" + ` should still change nothing. *Requests per second* also slows down clients that send wrong credentials.

*Roles* gives names the roles that an endpoint can ask for.`
