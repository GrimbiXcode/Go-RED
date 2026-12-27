// Package openapi provides the node that describes the HTTP endpoints of the
// flows in the OpenAPI format.
package openapi

import (
	"context"
	"fmt"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpauth"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	api "github.com/GrimbiXcode/Go-RED/internal/openapi"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Node is an openapi node.
type Node struct {
	info     api.Info
	listener string
	thisFlow bool
	prefix   string
}

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	rt, _ := registry.RuntimeFromContext(ctx)
	listener, _, err := httpserver.Resolve(rt.GetNode, n.listener, "")
	if err != nil {
		return fmt.Errorf("openapi: %w", err)
	}
	found, err := httpserver.Endpoints(listener)
	if err != nil {
		return fmt.Errorf("openapi: %w", err)
	}
	var endpoints []api.Endpoint
	for _, e := range found {
		if n.thisFlow && e.FlowID != rt.FlowID || !within(e.Path, n.prefix) {
			continue
		}
		endpoints = append(endpoints, api.Endpoint{Method: e.Method, Path: e.Path, Summary: e.Summary, Description: e.Details,
			Body: e.Body, Answer: e.Answer, Upload: e.Upload, Access: access(e)})
	}
	msg["payload"] = api.Describe(n.info, endpoints)
	out.Send(0, msg)
	return nil
}

// within reports whether a path is prefix or below it.
func within(path, prefix string) bool {
	rest, ok := strings.CutPrefix(path, prefix)
	return ok && (rest == "" || rest[0] == '/')
}

func access(e httpserver.Described) *api.Access {
	if e.Profile == nil {
		return nil
	}
	a := &api.Access{Roles: e.Roles}
	switch e.Profile.Method() {
	case httpauth.MethodBasic:
		a.Scheme = api.SchemeBasic
	case httpauth.MethodBearer:
		a.Scheme = api.SchemeToken
	case httpauth.MethodJWT, httpauth.MethodJWTKey:
		a.Scheme = api.SchemeJWT
	case httpauth.MethodCert:
		a.Scheme = api.SchemeCert
	default:
		a.Scheme = api.SchemeKey
		if e.Profile.Method() == httpauth.MethodHMAC {
			a.Scheme = api.SchemeSignature
		}
		if p, ok := e.Profile.(interface{ KeyHeader() string }); ok {
			a.Header = p.KeyHeader()
		}
	}
	return a
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	text := func(key, def string) string {
		if v := strings.TrimSpace(c.String(key, "")); v != "" {
			return v
		}
		return def
	}
	n.info = api.Info{Title: text("title", "Go-RED"), Version: text("version", "1.0.0"), Description: text("description", ""), Server: strings.TrimSuffix(text("server", ""), "/")}
	n.listener, n.prefix = text("listener", ""), strings.TrimSuffix(text("prefix", ""), "/")
	n.thisFlow = c.Bool("thisFlow", false)
	if n.prefix != "" && !strings.HasPrefix(n.prefix, "/") {
		return fmt.Errorf("openapi: the path must start with /, not %q", n.prefix)
	}
	return nil
}

func init() {
	text := func(label, placeholder string, order int, description string) registry.Property {
		return registry.Property{Type: "string", Default: "", Label: label, Placeholder: placeholder, Order: order, Widget: registry.WidgetText, Description: description}
	}
	about := text("Description", "", 3, "Markdown is possible")
	about.Widget = registry.WidgetTextarea
	listener := httpserver.ListenerProperty(4)
	err := registry.GetGlobalRegistry().RegisterFactory("openapi", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "openapi",
		Type:        "openapi",
		Name:        "OpenAPI",
		Description: "Describes the HTTP endpoints as OpenAPI",
		Category:    "network",
		Icon:        "file-code",
		Tags:        []string{"network", "http", "openapi", "swagger", "documentation", "api"},
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Asks for the description", Required: true}},
		Outputs:     []registry.Port{{ID: "output", Name: "Output", Description: "The description in msg.payload", Required: true}},
		ConfigSchema: registry.Schema{Properties: map[string]registry.Property{
			"title":       text("Title", "Go-RED", 1, ""),
			"version":     text("Version", "1.0.0", 2, "Of your interface"),
			"description": about,
			"listener":    listener,
			"thisFlow":    {Type: "boolean", Default: false, Label: "Only endpoints of this flow", Order: 5, Widget: registry.WidgetBoolean},
			"prefix":      text("Only below this path", "/api/v1", 6, ""),
			"server":      text("Address of the server", "https://api.example.com", 7, "Empty: where the description came from"),
		}},
		Help: "**Describes the `http in` nodes that run** in the OpenAPI format (3.1), from which other people and programs know how to call them. Wire it between an `http in` for `/openapi.json` and an `http response`.\n\n" +
			"Path, method, parameters in the path, the JSON schema of the body, uploads and the kind of access come from the nodes. What an endpoint is for and what it answers you write in `http in` under *API description*, where you can also leave it out.\n\n" +
			"Endpoints that are closed because they have no access profile are not listed, nor are WebSockets. The description says nothing about keys or passwords, but it tells how your interface is made: protect it, too, if it is not meant for all.\n\n" +
			"**The other way round**: *Import flow* in the menu takes an OpenAPI file and makes an endpoint for each operation in it.",
	})
	if err != nil {
		panic(err)
	}
}
