package logixplc

import (
	"github.com/GrimbiXcode/Go-RED/internal/logix"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Property is the property of a node that uses a controller.
func Property(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "Logix controller", Order: order, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"logix-plc"}}
}

func init() {
	when := func(property string, values ...string) *registry.Condition {
		return &registry.Condition{Property: property, Values: values}
	}
	err := registry.GetGlobalRegistry().RegisterFactory("logix-plc", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "logix-plc",
		Type:        "logix-plc",
		Name:        "Logix controller",
		Description: "An Allen-Bradley Logix controller and the values it has",
		Category:    "config",
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"host": {Type: "string", Default: "", Label: "Host", Order: 1, Widget: registry.WidgetText, Placeholder: "10.20.0.10"},
				"port": {Type: "number", Default: float64(44818), Min: base.FloatPtr(1), Max: base.FloatPtr(65535), Label: "Port", Order: 2, Widget: registry.WidgetNumber},
				"cpu": {Type: "string", Default: bySlot, Label: "CPU", Order: 3, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: bySlot, Label: "ControlLogix, CompactLogix (by slot)"}, {Value: micro, Label: "Micro800"}, {Value: byRoute, Label: "By a route"}}},
				"slot": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Max: base.FloatPtr(255), Label: "Slot", Order: 4, Widget: registry.WidgetNumber, VisibleWhen: when("cpu", bySlot),
					Description: "Always 0 for a CompactLogix"},
				"route": {Type: "string", Default: "1,0", Label: "Route", Order: 5, Widget: registry.WidgetText, Placeholder: "1,3,2,10.0.0.5,1,0", VisibleWhen: when("cpu", byRoute)},
				"writes": {Type: "string", Default: WriteNothing, Label: "Flows may write", Order: 6, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: WriteNothing, Label: "Nothing"}, {Value: WriteTags, Label: "The values below"}}},
				"timeoutMs": {Type: "number", Default: float64(2000), Min: base.FloatPtr(1), Label: "Wait for an answer", Order: 7, Widget: registry.WidgetDuration, Unit: "ms"},
				"tags": {Type: "array", Default: []any{}, Label: "Values", Group: "Values", Order: 8, Widget: registry.WidgetList, Items: &registry.Schema{
					Properties: map[string]registry.Property{
						"name":    {Type: "string", Default: "", Label: "Name (empty: the tag)", Order: 1, Widget: registry.WidgetText, Placeholder: "temperature"},
						"address": {Type: "string", Default: "", Label: "Tag", Order: 2, Widget: registry.WidgetText, Placeholder: "Program:Main.Oven[2].Temperature"},
						"type": {Type: "string", Default: logix.Auto, Label: "Type", Order: 3, Widget: registry.WidgetSelect, Options: []registry.Option{
							{Value: logix.Auto, Label: "As in the controller"}, {Value: logix.String, Label: "Text (a string type of your own)"}, {Value: logix.Raw, Label: "Bytes"}}},
						"count":  {Type: "number", Default: float64(1), Min: base.FloatPtr(1), Max: base.FloatPtr(10000), Label: "Elements (of an array)", Order: 4, Widget: registry.WidgetNumber},
						"scale":  {Type: "number", Default: float64(1), Label: "Factor", Order: 5, Widget: registry.WidgetNumber, VisibleWhen: when("type", logix.Auto)},
						"offset": {Type: "number", Default: float64(0), Label: "Offset", Order: 6, Widget: registry.WidgetNumber, VisibleWhen: when("type", logix.Auto)},
						"unit":   {Type: "string", Default: "", Label: "Unit", Order: 7, Widget: registry.WidgetText, Placeholder: "°C"},
					},
				}},
			},
			Required: []string{"host"},
		},
		Help: helpText,
		Icon: "cpu",
		Tags: []string{"config", "logix", "ethernet/ip", "ethernet-ip", "eip", "cip", "allen-bradley", "rockwell", "controllogix", "compactlogix", "micro800", "plc", "sps", "industrial"},
	})
	if err != nil {
		panic(err)
	}
}

const helpText = `**An Allen-Bradley Logix controller of Rockwell Automation and the values it has**, over EtherNet/IP. ` + "`logix read` and `logix write`" + ` use the values by their names.

It is for ControlLogix, CompactLogix and Micro800. PLC-5, SLC 500 and MicroLogix, which have no tags, are not possible, nor are drives and I/O modules.

- **Slot**: that of the CPU in the rack of a ControlLogix; the host is its network card. A CompactLogix has 0.
- **Route**: for a CPU behind others, pairs of a port and what is there. ` + "`1,3,2,10.0.0.5,1,0`" + ` goes to the card in slot 3, over its network to 10.0.0.5, and to slot 0 there.
- **Tag**: as in Studio 5000, ` + "`Speed`, `Program:Main.Speed`, `Oven[2].Temperature`, `Matrix[1,2]`" + `. ` + "`Word.5`" + ` is a bit of a number. The tag needs *External Access* Read/Write, or Read Only for reading.
- **Type**: the controller says it. A string type of your own needs *Text*. Of a structure, name the members, or take *Bytes* for a ` + "`buffer parser`" + `.
- **Elements**: more than 1 gives a list, from the element in the tag (` + "`List[10]`" + `) or the first one.
- **Factor**: the value in the flow is the number in the controller times the factor plus the offset. Writing goes the other way.
- **Flows may write**: off until you allow it. Every write is in the log of the server.

This protocol has **no login and no encryption**: every device that reaches the controller can read and write it, not only Go-RED. Let a firewall allow port 44818 only from the devices that need it. If the controller can do OPC UA, the ` + "`opcua` nodes" + ` are the better choice.

**These nodes were tested against simulated controllers only.** Try them on yours before you rely on them.

Logix controllers with the same settings share one connection, also across flows. A safety function belongs into the controller and never into a flow.
`
