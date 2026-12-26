package opcuaendpoint

import (
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/opcua"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func init() {
	when := func(property string, values ...string) *registry.Condition {
		return &registry.Condition{Property: property, Values: values}
	}
	tlsProperty := func(label, description string, order int, visible *registry.Condition) registry.Property {
		p := tlsconfig.Property(order)
		p.Label, p.Description, p.VisibleWhen = label, description, visible
		return p
	}
	secured := when("security", opcua.ModeEncrypt, opcua.ModeSign)
	policies := []registry.Option{{Value: opcua.PolicyBest, Label: "The best the server offers"}}
	for _, name := range opcua.Policies {
		policies = append(policies, registry.Option{Value: name, Label: name})
	}
	for _, name := range opcua.OldPolicies {
		policies = append(policies, registry.Option{Value: name, Label: name + " (outdated)"})
	}
	own := tlsProperty("Certificate of Go-RED", "Empty: the one this server makes for itself", 9, secured)
	own.Group, own.Explore = "Security", &registry.ExploreHint{Kind: registry.ExplorePeer}
	err := registry.GetGlobalRegistry().RegisterFactory("opcua-endpoint", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "opcua-endpoint",
		Type:        "opcua-endpoint",
		Name:        "OPC UA endpoint",
		Description: "An OPC UA server and the values it has",
		Category:    "config",
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"url": {Type: "string", Default: "", Label: "Address", Order: 1, Widget: registry.WidgetText, Placeholder: "opc.tcp://192.168.0.10:4840"},
				"login": {Type: "string", Default: opcua.LoginNone, Label: "Login", Order: 2, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: opcua.LoginNone, Label: "None (anonymous)"}, {Value: opcua.LoginUser, Label: "User and password"}, {Value: opcua.LoginCertificate, Label: "Certificate"}}},
				"user":            {Type: "string", Default: "", Label: "User", Order: 3, Widget: registry.WidgetText, VisibleWhen: when("login", opcua.LoginUser)},
				"password":        {Type: "string", Default: "", Label: "Password", Order: 4, Widget: registry.WidgetCredential, VisibleWhen: when("login", opcua.LoginUser)},
				"userCertificate": tlsProperty("Certificate to log in with", "A TLS configuration with certificate and key", 5, when("login", opcua.LoginCertificate)),

				"security": {Type: "string", Default: opcua.ModeEncrypt, Label: "Messages", Group: "Security", Order: 6, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: opcua.ModeEncrypt, Label: "Signed and encrypted"}, {Value: opcua.ModeSign, Label: "Signed"}, {Value: opcua.ModeNone, Label: "Not protected"}}},
				"policy":      {Type: "string", Default: opcua.PolicyBest, Label: "Security policy", Group: "Security", Order: 7, Widget: registry.WidgetSelect, VisibleWhen: secured, Options: policies},
				"certificate": own,
				"trust": {Type: "string", Default: trustListed, Label: "Accept as the server", Group: "Security", Order: 10, Widget: registry.WidgetSelect, VisibleWhen: secured, Options: []registry.Option{
					{Value: trustListed, Label: "These certificates"}, {Value: trustCA, Label: "Certificates of an authority"}, {Value: trustAny, Label: "Everybody (for tests only)"}}},
				"fingerprints": {Type: "array", Default: []any{}, Label: "SHA-256 of the certificates", Group: "Security", Order: 11, Widget: registry.WidgetStringList, VisibleWhen: when("trust", trustListed),
					Placeholder: "AB:12:…", Explore: &registry.ExploreHint{Kind: registry.ExplorePeer}},
				"ca": tlsProperty("Certificate authority", "A TLS configuration with the authority", 12, when("trust", trustCA)),

				"writes": {Type: "string", Default: WriteNothing, Label: "Flows may write", Group: "Permissions", Order: 13, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: WriteNothing, Label: "Nothing"}, {Value: WriteValues, Label: "The values below"}, {Value: WriteAll, Label: "Any node"}}},
				"methods": {Type: "boolean", Default: false, Label: "Flows may call methods", Group: "Permissions", Order: 14, Widget: registry.WidgetBoolean},

				"values": {Type: "array", Default: []any{}, Label: "Values", Group: "Values", Order: 15, Widget: registry.WidgetList,
					Explore: &registry.ExploreHint{Kind: opcua.ClassVariable, ID: "nodeId"}, Items: &registry.Schema{
						Properties: map[string]registry.Property{
							"name":   {Type: "string", Default: "", Label: "Name", Order: 1, Widget: registry.WidgetText, Placeholder: "speed"},
							"nodeId": {Type: "string", Default: "", Label: "Node ID", Order: 2, Widget: registry.WidgetText, Placeholder: "ns=2;s=Line1.Speed"},
							"unit":   {Type: "string", Default: "", Label: "Unit", Order: 3, Widget: registry.WidgetText, Placeholder: "m/s"},
						},
						Required: []string{"name", "nodeId"},
					}},
				"timeoutMs": {Type: "number", Default: float64(5000), Min: base.FloatPtr(1), Label: "Wait for an answer", Group: "Requests", Order: 16, Widget: registry.WidgetDuration, Unit: "ms"},
			},
			Required: []string{"url", "user"},
		},
		Help: helpText,
		Icon: "factory",
		Tags: []string{"config", "opc", "opcua", "opc-ua", "ua", "plc", "sps", "scada", "industrial"},
	})
	if err != nil {
		panic(err)
	}
}

const helpText = `**An OPC UA server, for example in a PLC, and the values it has.** The ` + "`opcua …`" + ` nodes use the values by their names. All nodes that use the same endpoint share one connection.

## Connecting for the first time
1. Enter the address and choose *Find* below *SHA-256 of the certificates*. Compare the certificate with the one the server shows on its own screen or in its tool, then accept it.
2. The server must accept Go-RED as well. The dialog shows the certificate of this Go-RED and saves it as a file. Many servers put the first attempt to connect into a list of rejected certificates: move it to the trusted ones there.
3. Choose *Find* below *Values* to pick values from the server.

- **Certificate of Go-RED**: this server makes one when it is first needed and keeps it for all endpoints. With a TLS configuration it is your own; it needs an RSA key, and its application URI must be in it.
- **Certificate authority**: the server needs no fingerprint if its certificate is from an authority you trust and names the host in the address.
- **Not protected**: anybody in the network can read along and change what is sent, a password perhaps included. Only for tests or a separate network.
- **Node ID**: ` + "`ns=2;s=Line1.Speed`" + `, or with the URI of the namespace, ` + "`nsu=http://example.com/line;s=Speed`" + `. The number of a namespace can change when somebody changes the program of the PLC, its URI does not; *Find* uses the URI.
- **Flows may write**, **Flows may call methods**: off until you allow it. The server checks in addition what the login may do. Every write and call is in the log of the server.
- **Connection**: if it breaks, Go-RED connects again and subscribes to everything again. PLCs allow only a few connections at a time: use one endpoint for all flows (*for all flows*).

` + base.NetworkHelp
