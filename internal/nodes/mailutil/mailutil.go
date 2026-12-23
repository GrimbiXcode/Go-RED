// Package mailutil holds what the e-mail nodes share: the connection to a
// mail server, the account, and OAuth.
package mailutil

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/hostguard"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// Ways to authenticate, as Node-RED names them.
const (
	AuthBasic  = "BASIC"
	AuthOAuth  = "XOAUTH2"
	AuthNone   = "NONE"
	dialExpiry = 30 * time.Second
)

// Account is the server and the login of an e-mail node.
type Account struct {
	Host     string
	Port     int
	Auth     string
	User     string
	Password string
	// Token is the message property with the OAuth access token. With
	// RawToken it holds the complete, base64 encoded XOAUTH2 response.
	Token    string
	RawToken bool
	// Verify checks the server's certificate.
	Verify bool
}

// ReadAccount reads the account from a node's configuration.
func ReadAccount(c base.Config, verifyKey string, defaultPort int) (Account, error) {
	a := Account{
		Host:     c.String("server", ""),
		Port:     c.Int("port", defaultPort),
		Auth:     c.String("authtype", AuthBasic),
		User:     c.String("userid", ""),
		Password: c.String("password", ""),
		Token:    c.String("token", ""),
		RawToken: !c.Bool("saslformat", true),
		Verify:   c.Bool(verifyKey, true),
	}
	switch {
	case a.Host == "":
		return a, fmt.Errorf("a server is required")
	case a.Port < 1 || a.Port > 65535:
		return a, fmt.Errorf("port %d is not valid", a.Port)
	case a.Auth != AuthBasic && a.Auth != AuthOAuth && a.Auth != AuthNone:
		return a, fmt.Errorf("unknown authentication %q", a.Auth)
	case a.Auth == AuthOAuth && a.Token == "":
		return a, fmt.Errorf("OAuth needs the message property that holds the access token")
	}
	return a, nil
}

// TLS is the client configuration for the server.
func (a Account) TLS() *tls.Config {
	return &tls.Config{ServerName: a.Host, InsecureSkipVerify: !a.Verify, MinVersion: tls.VersionTLS12}
}

// Dial connects to the server, with TLS from the start if implicitTLS. The
// connection is closed when ctx ends; release stops that and closes it.
func (a Account) Dial(ctx context.Context, implicitTLS bool) (conn net.Conn, release func(), err error) {
	dialCtx, cancel := context.WithTimeout(ctx, dialExpiry)
	defer cancel()
	conn, err = hostguard.Dial(dialCtx, net.Dialer{}, "tcp", net.JoinHostPort(a.Host, strconv.Itoa(a.Port)))
	if err != nil {
		return nil, nil, err
	}
	if implicitTLS {
		secure := tls.Client(conn, a.TLS())
		if err := secure.HandshakeContext(dialCtx); err != nil {
			_ = conn.Close()
			return nil, nil, err
		}
		conn = secure
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	return conn, func() { stop(); _ = conn.Close() }, nil
}

// OAuthResponse is the initial response of the XOAUTH2 mechanism, with the
// access token from msg.
func (a Account) OAuthResponse(msg registry.Msg) ([]byte, error) {
	value, _ := typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: a.Token}.Get(typedvalue.PropertyResolver{Message: msg})
	token, _ := value.(string)
	if token == "" {
		return nil, fmt.Errorf("msg.%s holds no access token", a.Token)
	}
	if a.RawToken {
		raw, err := base64.StdEncoding.DecodeString(token)
		if err != nil {
			return nil, fmt.Errorf("msg.%s is not a base64 encoded XOAUTH2 response", a.Token)
		}
		return raw, nil
	}
	return []byte("user=" + a.User + "\x01auth=Bearer " + token + "\x01\x01"), nil
}

// Properties are the schema properties of the account, in the group
// "Login", ordered from order on.
func Properties(order int) map[string]registry.Property {
	basic := &registry.Condition{Property: "authtype", Values: []string{AuthBasic}}
	oauth := &registry.Condition{Property: "authtype", Values: []string{AuthOAuth}}
	return map[string]registry.Property{
		"authtype": {
			Type: "string", Label: "Authentication", Group: "Login", Order: order, Widget: registry.WidgetSelect, Default: AuthBasic,
			Options: []registry.Option{{Value: AuthBasic, Label: "User and password"}, {Value: AuthOAuth, Label: "OAuth 2 (token in the message)"}, {Value: AuthNone, Label: "None"}},
		},
		"userid":   {Type: "string", Label: "User", Group: "Login", Order: order + 1, Widget: registry.WidgetText, Default: "", VisibleWhen: &registry.Condition{Property: "authtype", Values: []string{AuthBasic, AuthOAuth}}},
		"password": {Type: "string", Label: "Password", Group: "Login", Order: order + 2, Widget: registry.WidgetCredential, Default: "", VisibleWhen: basic},
		"token": {
			Type: "string", Label: "Token in msg.", Group: "Login", Order: order + 3, Widget: registry.WidgetText, Default: "oauth2Response.access_token", VisibleWhen: oauth,
		},
		"saslformat": {
			Type: "boolean", Label: "Build the XOAUTH2 response from the token", Group: "Login", Order: order + 4, Widget: registry.WidgetBoolean, Default: true, VisibleWhen: oauth,
			Description: "Off: the token is already base64 encoded",
		},
	}
}
