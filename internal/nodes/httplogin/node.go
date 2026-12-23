// Package httplogin provides the "http-login" config node: how requests of
// flows log in to another server. It is the counterpart of "http-auth",
// which decides who may call an endpoint of this one. The work is done by
// httpclient.Login.
package httplogin

import (
	"context"
	"fmt"
	"net/http"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpclient"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node holds the login.
type Node struct {
	login      *httpclient.Login
	connection httpclient.Connection
	rt         *registry.NodeRuntime
}

// Login implements httpclient.Provider.
func (n *Node) Login() *httpclient.Login { return n.login }

// Open implements registry.Opener: getting a token may need a tls-config and
// a proxy node. A login service flows may not connect to shows on the node.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.rt = rt
	if t := n.login.Tokens; t != nil {
		base.WarnTarget(registry.WithRuntime(context.Background(), rt), base.URLAddress(t.URL))
	}
	return nil
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	c := base.Config(config)
	l := &httpclient.Login{
		Method: c.String("method", httpclient.MethodAPIKey),
		User:   c.String("user", ""),
		Hosts:  base.TrimmedList(c.StringSlice("hosts")),
	}
	switch l.Method {
	case httpclient.MethodBasic, httpclient.MethodDigest:
		l.Secret = c.String("password", "")
	case httpclient.MethodBearer:
		l.Secret = c.String("token", "")
	case httpclient.MethodAPIKey:
		l.Secret = c.String("key", "")
		name := c.String("keyName", "X-API-Key")
		if c.String("keyIn", "header") == "query" {
			l.Parameter = name
		} else {
			l.Header = name
		}
		if name == "" {
			return fmt.Errorf("http-login: the name for the key is missing")
		}
	case httpclient.MethodOAuth:
		n.connection = httpclient.Connection{TLS: c.String("tls", ""), Proxy: c.String("proxy", "")}
		l.Tokens = &httpclient.TokenSource{
			URL: c.String("tokenUrl", ""), ClientID: c.String("clientId", ""), ClientSecret: c.String("clientSecret", ""),
			Scope: c.String("scope", ""), Audience: c.String("audience", ""), InBody: c.String("clientAuth", "basic") == "body",
			Transport: func() (*http.Transport, error) { return n.connection.Transport(n.rt) },
		}
	case httpclient.MethodNone:
		return fmt.Errorf("http-login: a method is needed")
	}
	if err := l.Check(); err != nil {
		return fmt.Errorf("http-login: %w", err)
	}
	n.login = l
	return nil
}

func when(methods ...string) *registry.Condition {
	return &registry.Condition{Property: "method", Values: methods}
}

func init() {
	const service = "Login service"
	oauth := when(httpclient.MethodOAuth)
	err := registry.GetGlobalRegistry().RegisterFactory("http-login", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "http-login",
		Type:        "http-login",
		Name:        "HTTP Login",
		Description: "How requests log in to another server",
		Category:    "config",
		Inputs:      []registry.Port{},
		Outputs:     []registry.Port{},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"method": {Type: "string", Default: httpclient.MethodAPIKey, Label: "Log in with", Order: 1, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: httpclient.MethodAPIKey, Label: "API key"},
					{Value: httpclient.MethodOAuth, Label: "OAuth 2.0 (client credentials)"},
					{Value: httpclient.MethodBasic, Label: "User name and password (Basic)"},
					{Value: httpclient.MethodDigest, Label: "User name and password (Digest)"},
					{Value: httpclient.MethodBearer, Label: "Bearer token (fixed)"},
				}},
				"user":     {Type: "string", Default: "", Label: "User", Order: 2, Widget: registry.WidgetText, VisibleWhen: when(httpclient.MethodBasic, httpclient.MethodDigest)},
				"password": {Type: "string", Default: "", Label: "Password", Order: 3, Widget: registry.WidgetCredential, VisibleWhen: when(httpclient.MethodBasic, httpclient.MethodDigest)},
				"token":    {Type: "string", Default: "", Label: "Token", Order: 4, Widget: registry.WidgetCredential, VisibleWhen: when(httpclient.MethodBearer)},
				"key":      {Type: "string", Default: "", Label: "Key", Order: 5, Widget: registry.WidgetCredential, VisibleWhen: when(httpclient.MethodAPIKey)},
				"keyIn": {Type: "string", Default: "header", Label: "Send it in", Order: 6, Widget: registry.WidgetSelect, VisibleWhen: when(httpclient.MethodAPIKey),
					Options:     []registry.Option{{Value: "header", Label: "A header"}, {Value: "query", Label: "The address (query)"}},
					Description: "Better a header: addresses end up in logs"},
				"keyName":      {Type: "string", Default: "X-API-Key", Label: "Name", Order: 7, Widget: registry.WidgetText, VisibleWhen: when(httpclient.MethodAPIKey)},
				"tokenUrl":     {Type: "string", Default: "", Label: "Address for tokens", Placeholder: "https://login.example/oauth2/token", Group: service, Order: 8, Widget: registry.WidgetText, VisibleWhen: oauth},
				"clientId":     {Type: "string", Default: "", Label: "Client ID", Group: service, Order: 9, Widget: registry.WidgetText, VisibleWhen: oauth},
				"clientSecret": {Type: "string", Default: "", Label: "Client secret", Group: service, Order: 10, Widget: registry.WidgetCredential, VisibleWhen: oauth},
				"scope":        {Type: "string", Default: "", Label: "Scope", Placeholder: "orders.read orders.write", Group: service, Order: 11, Widget: registry.WidgetText, VisibleWhen: oauth},
				"audience":     {Type: "string", Default: "", Label: "Audience", Group: service, Order: 12, Widget: registry.WidgetText, VisibleWhen: oauth, Description: "Only if the service asks for one"},
				"clientAuth": {Type: "string", Default: "basic", Label: "Send ID and secret", Group: service, Order: 13, Widget: registry.WidgetSelect, VisibleWhen: oauth,
					Options: []registry.Option{{Value: "basic", Label: "As a Basic login"}, {Value: "body", Label: "In the form"}}},
				"tls":   {Type: "string", Default: "", Label: "TLS configuration", Group: service, Order: 14, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"tls-config"}, VisibleWhen: oauth},
				"proxy": {Type: "string", Default: "", Label: "Proxy", Group: service, Order: 15, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"http proxy"}, VisibleWhen: oauth},
				"hosts": {Type: "array", Default: []interface{}{}, Label: "Only for these servers", Placeholder: "erp.example.com", Group: "Limits", Order: 16, Widget: registry.WidgetStringList,
					Description: "Also host:port or *.example.com; empty: every server"},
			},
			Required: []string{"method"},
		},
		Help: helpText,
		Icon: "key",
		Tags: []string{"config", "http", "login", "auth", "password", "api key", "token", "oauth", "oauth2", "client credentials"},
	})
	if err != nil {
		panic(err)
	}
}

const helpText = `**How requests log in to another server.** ` + "`http request`" + ` nodes choose a profile under *Authentication*; many can share one, so a new password is entered once. Who may call the endpoints of *this* server is set with ` + "`http-auth`" + `.

- **API key**: sent in a header of your choice, or in the address if the server wants that.
- **OAuth 2.0**: gets a token from the login service with client ID and secret (Keycloak, Microsoft Entra ID, Auth0 and others), uses it until shortly before it ends and then gets a new one. If the server refuses a token early, one new token is tried. The address must start with ` + "`https://`" + `.
- **Basic**, **Digest**, **Bearer token**: a fixed user or token.

*Only for these servers* protects the login where a flow takes the address from a message. A redirect to another server never gets the login.

` + base.NetworkHelp
