package knxgateway

import (
	"github.com/GrimbiXcode/Go-RED/internal/knx"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Property is the property of a node that uses a gateway.
func Property(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "KNX gateway", Order: order, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"knx-gateway"}}
}

func init() {
	when := func(values ...string) *registry.Condition {
		return &registry.Condition{Property: "way", Values: values}
	}
	err := registry.GetGlobalRegistry().RegisterFactory("knx-gateway", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "knx-gateway",
		Type:        "knx-gateway",
		Name:        "KNX gateway",
		Description: "A KNX installation and its group addresses",
		Category:    "config",
		Icon:        "building-2",
		Tags:        []string{"config", "knx", "eib", "knxnet/ip", "ets", "building", "gebäude", "industrial"},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"way": {Type: "string", Default: knx.TunnelUDP, Label: "Connect", Order: 1, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: knx.TunnelUDP, Label: "To a gateway (tunnelling, UDP)"}, {Value: knx.TunnelTCP, Label: "To a gateway (tunnelling, TCP)"}, {Value: knx.Routing, Label: "With the routers (routing, multicast)"}}},
				"host": {Type: "string", Default: "", Label: "Host", Order: 2, Widget: registry.WidgetText, Placeholder: "10.30.0.5", VisibleWhen: when(knx.TunnelUDP, knx.TunnelTCP)},
				"port": {Type: "number", Default: float64(knx.DefaultPort), Min: base.FloatPtr(1), Max: base.FloatPtr(65535), Label: "Port", Order: 3, Widget: registry.WidgetNumber},
				"nat": {Type: "boolean", Default: false, Label: "NAT", Order: 4, Widget: registry.WidgetBoolean, VisibleWhen: when(knx.TunnelUDP),
					Description: "If this server is in a container or behind a router"},
				"multicast": {Type: "string", Default: knx.Multicast, Label: "Multicast address", Order: 5, Widget: registry.WidgetText, VisibleWhen: when(knx.Routing)},
				"interface": {Type: "string", Default: "", Label: "Network interface", Order: 6, Widget: registry.WidgetText, Placeholder: "eth1", VisibleWhen: when(knx.Routing), Description: "Empty: the system decides"},
				"source": {Type: "string", Default: "15.15.250", Label: "Address of this server", Order: 7, Widget: registry.WidgetText, VisibleWhen: when(knx.Routing),
					Description: "One that no device has"},
				"writes": {Type: "string", Default: WriteNothing, Label: "Flows may write", Order: 8, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: WriteNothing, Label: "Nothing"}, {Value: WriteValues, Label: "The values below"}}},
				"values": {Type: "array", Default: []any{}, Label: "Values", Group: "Values", Order: 9, Widget: registry.WidgetList, Items: &registry.Schema{
					Properties: map[string]registry.Property{
						"name":    {Type: "string", Default: "", Label: "Name (empty: the address)", Order: 1, Widget: registry.WidgetText, Placeholder: "temperature"},
						"address": {Type: "string", Default: "", Label: "Group address", Order: 2, Widget: registry.WidgetText, Placeholder: "1/2/3"},
						"type":    {Type: "string", Default: "", Label: "Datapoint type (empty: bytes)", Order: 3, Widget: registry.WidgetText, Placeholder: "9.001"},
						"unit":    {Type: "string", Default: "", Label: "Unit (empty: that of the type)", Order: 4, Widget: registry.WidgetText, Placeholder: "°C"},
					},
				}},
				"ets": {Type: "string", Default: "", Label: "Export from the ETS", Group: "Values", Order: 10, Widget: registry.WidgetTextarea, Placeholder: "<GroupAddress-Export …",
					Description: "The XML of the group addresses"},
			},
		},
		Help: `**The way to a KNX installation and the names of its group addresses.** ` + "`knx in`, `knx out` and `knx read`" + ` use the values by their names.

- **To a gateway**: a KNX IP interface or router. It has only a few connections, often one to five, so all nodes with the same settings share one. TCP needs a newer gateway.
- **With the routers**: for a network with KNX IP routers. Every router passes everything on; in Docker, this needs the network of the host (` + "`--network host`" + `).
- **NAT**: switch it on if the gateway accepts the connection but nothing arrives, for example in Docker.
- **Flows may write**: off until you allow it. Every write is in the log of the server.

**Values** can be entered one by one, or taken from the ETS: export the group addresses there as XML and paste the text here. If a name exists more than once, its address follows it: ` + "`Status (1/2/3)`" + `. The list counts more than the export.

| Datapoint type | Value |
|---|---|
| 1 | ` + "`true` or `false`" + ` |
| 5.001, 5.003 | percent, degrees |
| 5 to 9, 12 to 14, 20, 29 | number |
| 2 | ` + "`{control, value}`" + ` |
| 3 | ` + "`{control, step}`" + `: control is brighter or down, step 0 is stop |
| 4, 16 | text |
| 10, 11, 19 | ` + "`13:45:00`, `2026-12-31`, `2026-12-31T13:45:00`" + `; also ms since 1970 for writing |
| 17, 18 | scene from 1 to 64, ` + "`{scene, learn}`" + ` |
| 232 | colour like ` + "`#ff8800`" + ` |

This connection has **no login and no encryption**: whoever reaches the gateway can switch everything. KNX IP Secure is not supported. Keep the network of the building apart from others.

**These nodes were tested against other KNX programs, not against real devices.** Try them on yours before you rely on them. A safety function belongs into the installation and never into a flow.
`,
	})
	if err != nil {
		panic(err)
	}
}
