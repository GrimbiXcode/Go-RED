package bacnetdevice

import (
	"github.com/GrimbiXcode/Go-RED/internal/bacnet"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/bacnetnetwork"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Property is the property of a node that uses a device.
func Property(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "BACnet device", Order: order, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"bacnet-device"}}
}

func init() {
	when := func(values ...string) *registry.Condition { return &registry.Condition{Property: "by", Values: values} }
	err := registry.GetGlobalRegistry().RegisterFactory("bacnet-device", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "bacnet-device",
		Type:        "bacnet-device",
		Name:        "BACnet device",
		Description: "A BACnet/IP device and the values it has",
		Category:    "config",
		Icon:        "building-2",
		Tags:        []string{"config", "bacnet", "bacnet/ip", "building", "hvac", "gebäude", "industrial"},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"network": bacnetnetwork.Property(1),
				"by": {Type: "string", Default: byID, Label: "Find it by", Order: 2, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: byID, Label: "Its number (asks all devices)"}, {Value: byAddress, Label: "Its address"}, {Value: byRouter, Label: "The address of a router to it"}}},
				"deviceId": {Type: "number", Min: base.FloatPtr(0), Max: base.FloatPtr(4194302), Label: "Number of the device", Order: 3, Widget: registry.WidgetNumber, Placeholder: "1234", VisibleWhen: when(byID),
					Description: "Its instance"},
				"host":          {Type: "string", Default: "", Label: "Host", Order: 4, Widget: registry.WidgetText, Placeholder: "10.20.0.30", VisibleWhen: when(byAddress, byRouter)},
				"port":          {Type: "number", Default: float64(bacnet.DefaultPort), Min: base.FloatPtr(1), Max: base.FloatPtr(65535), Label: "Port", Order: 5, Widget: registry.WidgetNumber, VisibleWhen: when(byAddress, byRouter)},
				"networkNumber": {Type: "number", Default: float64(1), Min: base.FloatPtr(1), Max: base.FloatPtr(65534), Label: "Network behind the router", Order: 6, Widget: registry.WidgetNumber, VisibleWhen: when(byRouter)},
				"mac": {Type: "string", Default: "", Label: "Address in that network", Order: 7, Widget: registry.WidgetText, Placeholder: "12", VisibleWhen: when(byRouter),
					Description: "MS/TP: 0 to 127; BACnet/IP: host:port"},
				"writes": {Type: "string", Default: WriteNothing, Label: "Flows may write", Order: 8, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: WriteNothing, Label: "Nothing"}, {Value: WriteValues, Label: "The values below"}}},
				"values": {Type: "array", Default: []any{}, Label: "Values", Group: "Values", Order: 9, Widget: registry.WidgetList, Items: &registry.Schema{
					Properties: map[string]registry.Property{
						"name":     {Type: "string", Default: "", Label: "Name (empty: the object)", Order: 1, Widget: registry.WidgetText, Placeholder: "temperature"},
						"object":   {Type: "string", Default: "", Label: "Object", Order: 2, Widget: registry.WidgetText, Placeholder: "AI 3 or analog-input,3"},
						"property": {Type: "string", Default: "present-value", Label: "Property", Order: 3, Widget: registry.WidgetText, Placeholder: "present-value"},
						"unit":     {Type: "string", Default: "", Label: "Unit", Order: 4, Widget: registry.WidgetText, Placeholder: "°C"},
					},
				}},
			},
		},
		Help: `**A device in the BACnet/IP network of a building and the values it has.** ` + "`bacnet read`, `bacnet write` and `bacnet subscribe`" + ` use the values by their names. ` + "`bacnet discover`" + ` lists devices and what they have.

- **Its number** finds the device wherever it is, also behind a router, but only as far as broadcasts go (see *BACnet network*). With **its address** nobody else is asked.
- **Router**: for devices in an MS/TP network, for example, that broadcasts do not reach.
- **Object**: ` + "`AI 3`, `analog-input,3` or `0:3`" + `. The short names are AI, AO, AV, BI, BO, BV, MI, MO and MV.
- **Property**: ` + "`present-value`" + ` is the value itself. Others are ` + "`status-flags`, `out-of-service`, `object-name`, `units`, `priority-array[8]`" + ` or a number.
- **Flows may write**: off until you allow it. Every write is in the log of the server.

Analog values are numbers, binary ones ` + "`true` and `false`" + `, and multi-state ones the number of the state, from 1.

BACnet/IP has **no login and no encryption**: every device in the network can read and write, not only Go-RED. Keep the network of the building apart from others.

**These nodes were tested against other BACnet programs, not against real devices.** Try them on yours before you rely on them. A safety function belongs into the controller and never into a flow.
`,
	})
	if err != nil {
		panic(err)
	}
}
