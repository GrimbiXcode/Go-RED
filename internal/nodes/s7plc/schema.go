package s7plc

import (
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/s7"
)

// fromAddress takes the type that the address stands for.
const fromAddress = "auto"

// Property is the property of a node that uses a controller.
func Property(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "S7 controller", Order: order, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"s7-plc"}}
}

func init() {
	when := func(property string, values ...string) *registry.Condition {
		return &registry.Condition{Property: property, Values: values}
	}
	numbers := []registry.Option{
		{Value: s7.Int, Label: "INT"}, {Value: s7.DInt, Label: "DINT, TIME"}, {Value: s7.Real, Label: "REAL"}, {Value: s7.UInt, Label: "UINT"}, {Value: s7.UDInt, Label: "UDINT"},
		{Value: s7.Byte, Label: "BYTE"}, {Value: s7.Word, Label: "WORD"}, {Value: s7.DWord, Label: "DWORD"}, {Value: s7.SInt, Label: "SINT"}, {Value: s7.USInt, Label: "USINT"},
		{Value: s7.LInt, Label: "LINT"}, {Value: s7.ULInt, Label: "ULINT"}, {Value: s7.LReal, Label: "LREAL"},
	}
	types := []registry.Option{{Value: fromAddress, Label: "From the address"}, {Value: s7.Bool, Label: "BOOL"}}
	types = append(types, numbers...)
	types = append(types, registry.Option{Value: s7.String, Label: "STRING"}, registry.Option{Value: s7.WString, Label: "WSTRING"}, registry.Option{Value: s7.Char, Label: "Array of CHAR"},
		registry.Option{Value: s7.DateAndTime, Label: "DATE_AND_TIME"}, registry.Option{Value: s7.DTL, Label: "DTL"})
	scalable := []string{fromAddress}
	for _, o := range numbers {
		scalable = append(scalable, o.Value)
	}
	err := registry.GetGlobalRegistry().RegisterFactory("s7-plc", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "s7-plc",
		Type:        "s7-plc",
		Name:        "S7 controller",
		Description: "A Siemens S7 controller and the values it has",
		Category:    "config",
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"host": {Type: "string", Default: "", Label: "Host", Order: 1, Widget: registry.WidgetText, Placeholder: "10.20.0.10"},
				"port": {Type: "number", Default: float64(102), Min: base.FloatPtr(1), Max: base.FloatPtr(65535), Label: "Port", Order: 2, Widget: registry.WidgetNumber},
				"cpu": {Type: "string", Default: byRack, Label: "CPU", Order: 3, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: byRack, Label: "By rack and slot"}, {Value: byTSAP, Label: "By TSAP (LOGO!, S7-200)"}}},
				"rack": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Max: base.FloatPtr(7), Label: "Rack", Order: 4, Widget: registry.WidgetNumber, VisibleWhen: when("cpu", byRack)},
				"slot": {Type: "number", Default: float64(1), Min: base.FloatPtr(0), Max: base.FloatPtr(31), Label: "Slot", Order: 5, Widget: registry.WidgetNumber, VisibleWhen: when("cpu", byRack),
					Description: "1 for S7-1200 and S7-1500, 2 for S7-300"},
				"connectAs": {Type: "string", Default: "basic", Label: "Connect as", Order: 6, Widget: registry.WidgetSelect, VisibleWhen: when("cpu", byRack), Options: []registry.Option{
					{Value: "basic", Label: "Other device (S7 basic)"}, {Value: "op", Label: "Operator panel (OP)"}, {Value: "pg", Label: "Programming device (PG)"}},
					Description: "The controller has a few connections of each kind"},
				"localTSAP":  {Type: "string", Default: "01.00", Label: "Own TSAP", Order: 7, Widget: registry.WidgetText, Placeholder: "01.00", VisibleWhen: when("cpu", byTSAP)},
				"remoteTSAP": {Type: "string", Default: "02.00", Label: "TSAP of the controller", Order: 8, Widget: registry.WidgetText, Placeholder: "02.00", VisibleWhen: when("cpu", byTSAP)},
				"writes": {Type: "string", Default: WriteNothing, Label: "Flows may write", Order: 9, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: WriteNothing, Label: "Nothing"}, {Value: WriteTags, Label: "The values below"}, {Value: WriteAll, Label: "Any address"}}},
				"timeoutMs": {Type: "number", Default: float64(2000), Min: base.FloatPtr(1), Label: "Wait for an answer", Order: 10, Widget: registry.WidgetDuration, Unit: "ms"},
				"tags": {Type: "array", Default: []any{}, Label: "Values", Group: "Values", Order: 11, Widget: registry.WidgetList, Items: &registry.Schema{
					Properties: map[string]registry.Property{
						"name":    {Type: "string", Default: "", Label: "Name", Order: 1, Widget: registry.WidgetText, Placeholder: "temperature"},
						"address": {Type: "string", Default: "", Label: "Address", Order: 2, Widget: registry.WidgetText, Placeholder: "DB1.DBD4"},
						"type":    {Type: "string", Default: fromAddress, Label: "Type", Order: 3, Widget: registry.WidgetSelect, Options: types},
						"length": {Type: "number", Default: float64(s7.MaxText), Min: base.FloatPtr(1), Max: base.FloatPtr(s7.MaxText), Label: "Characters (as declared)", Order: 4, Widget: registry.WidgetNumber,
							VisibleWhen: when("type", s7.String, s7.WString, s7.Char)},
						"scale":  {Type: "number", Default: float64(1), Label: "Factor", Order: 5, Widget: registry.WidgetNumber, VisibleWhen: when("type", scalable...)},
						"offset": {Type: "number", Default: float64(0), Label: "Offset", Order: 6, Widget: registry.WidgetNumber, VisibleWhen: when("type", scalable...)},
						"unit":   {Type: "string", Default: "", Label: "Unit", Order: 7, Widget: registry.WidgetText, Placeholder: "°C"},
					},
				}},
			},
			Required: []string{"host"},
		},
		Help: helpText,
		Icon: "cpu",
		Tags: []string{"config", "s7", "siemens", "simatic", "step 7", "tia", "plc", "sps", "logo", "industrial"},
	})
	if err != nil {
		panic(err)
	}
}

const helpText = `**A Siemens S7 controller and the values it has.** ` + "`s7 read` and `s7 write`" + ` use the values by their names.

**An S7-1200 or S7-1500 has to be opened for this**, in TIA Portal:

1. In the properties of the CPU, *Protection & Security*, *Connection mechanisms*: permit access with PUT/GET.
2. In the properties of the data block: switch *Optimized block access* off, and compile and load it. Only then its values have fixed addresses.

This protocol has **no login and no encryption**. With PUT/GET permitted, every device that reaches the controller can read and write it, not only Go-RED. If the controller can do OPC UA, use the ` + "`opcua` nodes" + ` instead. If not, let a firewall allow port 102 only from this server.

- **Rack and slot**: 0 and 1 for an S7-1200 or S7-1500, 0 and 2 for an S7-300. The hardware configuration of an S7-400 shows them. A LOGO! needs the TSAPs of the connection set up in it.
- **Address**: as in the block or the tag table, ` + "`DB1.DBD4`, `DB1.DBX0.3`, `M10.1`, `IW2` or `QB0`" + `, also with E and A. ` + "`DB1.4`" + ` takes the offset that TIA Portal shows, and ` + "`DB1,REAL4`" + ` is the notation of node-red-contrib-s7. Counters, timers and arrays are not possible.
- **Type**: *From the address* takes BOOL, BYTE, WORD or DWORD. For signed numbers and REAL, choose the type. The characters of a text are those declared: 30 for STRING[30], 254 for a plain STRING.
- **Factor**: the value in the flow is the number in the controller times the factor plus the offset. Writing goes the other way.
- **Dates** are text such as ` + "`2026-01-31T12:00:00`" + `: what the clock of the controller shows, without a time zone.
- **Flows may write**: off until you allow it. Every write is in the log of the server.

**These nodes were tested against simulated controllers only.** Try them on yours before you rely on them.

S7 controllers with the same settings share one connection, also across flows. A safety function belongs into the controller and never into a flow.
`
