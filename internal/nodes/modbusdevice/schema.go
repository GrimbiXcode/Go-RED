package modbusdevice

import (
	"github.com/GrimbiXcode/Go-RED/internal/modbus"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// AreaOptions are the kinds of values a device has.
var AreaOptions = []registry.Option{
	{Value: modbus.Holding, Label: "Holding register"}, {Value: modbus.Input, Label: "Input register"},
	{Value: modbus.Coil, Label: "Coil"}, {Value: modbus.Discrete, Label: "Discrete input"},
}

// Property is the property of a node that uses a device.
func Property(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "Modbus device", Order: order, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"modbus-device"}}
}

func init() {
	when := func(property string, values ...string) *registry.Condition {
		return &registry.Condition{Property: property, Values: values}
	}
	network, line := when("connection", OverTCP, OverRTUTCP), when("connection", OverSerial)
	tlsProperty := tlsconfig.Property(4)
	tlsProperty.VisibleWhen = network
	err := registry.GetGlobalRegistry().RegisterFactory("modbus-device", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "modbus-device",
		Type:        "modbus-device",
		Name:        "Modbus device",
		Description: "A Modbus device and the values it has",
		Category:    "config",
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"connection": {Type: "string", Default: OverTCP, Label: "Connection", Order: 1, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: OverTCP, Label: "Modbus TCP"}, {Value: OverSerial, Label: "Modbus RTU (serial port)"}, {Value: OverRTUTCP, Label: "Modbus RTU over TCP (converter)"}}},
				"host":       {Type: "string", Default: "", Label: "Host", Order: 2, Widget: registry.WidgetText, Placeholder: "10.20.0.15", VisibleWhen: network},
				"port":       {Type: "number", Default: float64(502), Min: base.FloatPtr(1), Max: base.FloatPtr(65535), Label: "Port", Order: 3, Widget: registry.WidgetNumber, VisibleWhen: network},
				"tls":        tlsProperty,
				"serialport": {Type: "string", Default: "", Label: "Serial port", Order: 5, Widget: registry.WidgetText, Placeholder: "/dev/ttyUSB0", VisibleWhen: line},
				"baud":       {Type: "number", Default: float64(19200), Min: base.FloatPtr(1), Label: "Baud rate", Order: 6, Widget: registry.WidgetNumber, VisibleWhen: line},
				"databits":   {Type: "number", Default: float64(8), Min: base.FloatPtr(7), Max: base.FloatPtr(8), Label: "Data bits", Order: 7, Widget: registry.WidgetNumber, VisibleWhen: line},
				"parity": {Type: "string", Default: "even", Label: "Parity", Order: 8, Widget: registry.WidgetSelect, VisibleWhen: line, Options: []registry.Option{
					{Value: "even", Label: "Even"}, {Value: "odd", Label: "Odd"}, {Value: "none", Label: "None"}}},
				"stopbits": {Type: "string", Default: "1", Label: "Stop bits", Order: 9, Widget: registry.WidgetSelect, VisibleWhen: line, Options: []registry.Option{
					{Value: "1", Label: "1"}, {Value: "2", Label: "2"}}},
				"unit": {Type: "number", Default: float64(1), Min: base.FloatPtr(0), Max: base.FloatPtr(255), Label: "Unit", Order: 10, Widget: registry.WidgetNumber,
					Description: "Number of the device on the bus or behind the gateway"},
				"writes": {Type: "string", Default: WriteNothing, Label: "Flows may write", Order: 11, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: WriteNothing, Label: "Nothing"}, {Value: WriteTags, Label: "The values below"}, {Value: WriteAll, Label: "Any address"}}},

				"numbering": {Type: "string", Default: "0", Label: "First address", Group: "Values", Order: 12, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: "0", Label: "0 (as sent)"}, {Value: "1", Label: "1 (as in 40001)"}}, Description: "How the data sheet of the device counts"},
				"order": {Type: "string", Default: modbus.ABCD, Label: "Byte order", Group: "Values", Order: 13, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: modbus.ABCD, Label: "ABCD (big endian)"}, {Value: modbus.CDAB, Label: "CDAB (registers swapped)"},
					{Value: modbus.BADC, Label: "BADC (bytes swapped)"}, {Value: modbus.DCBA, Label: "DCBA (little endian)"}}, Description: "Of numbers with 32 and 64 bits"},
				"tags": {Type: "array", Default: []any{}, Label: "Values", Group: "Values", Order: 14, Widget: registry.WidgetList, Items: &registry.Schema{
					Properties: map[string]registry.Property{
						"name":    {Type: "string", Default: "", Label: "Name", Order: 1, Widget: registry.WidgetText, Placeholder: "power"},
						"area":    {Type: "string", Default: modbus.Holding, Label: "Kind", Order: 2, Widget: registry.WidgetSelect, Options: AreaOptions},
						"address": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Max: base.FloatPtr(65536), Label: "Address", Order: 3, Widget: registry.WidgetNumber},
						"type": {Type: "string", Default: modbus.Uint16, Label: "Type", Order: 4, Widget: registry.WidgetSelect, VisibleWhen: when("area", modbus.Holding, modbus.Input), Options: []registry.Option{
							{Value: modbus.Uint16, Label: "uint16"}, {Value: modbus.Int16, Label: "int16"}, {Value: modbus.Uint32, Label: "uint32"}, {Value: modbus.Int32, Label: "int32"},
							{Value: modbus.Float32, Label: "float32"}, {Value: modbus.Uint64, Label: "uint64"}, {Value: modbus.Int64, Label: "int64"}, {Value: modbus.Float64, Label: "float64"},
							{Value: modbus.Bit, Label: "one bit"}, {Value: modbus.String, Label: "text"}}},
						"bit":    {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Max: base.FloatPtr(15), Label: "Bit (0 = lowest)", Order: 5, Widget: registry.WidgetNumber, VisibleWhen: when("type", modbus.Bit)},
						"length": {Type: "number", Default: float64(1), Min: base.FloatPtr(1), Max: base.FloatPtr(modbus.MaxWriteRegisters), Label: "Registers", Order: 6, Widget: registry.WidgetNumber, VisibleWhen: when("type", modbus.String)},
						"scale":  {Type: "number", Default: float64(1), Label: "Factor", Order: 7, Widget: registry.WidgetNumber, VisibleWhen: when("area", modbus.Holding, modbus.Input)},
						"offset": {Type: "number", Default: float64(0), Label: "Offset", Order: 8, Widget: registry.WidgetNumber, VisibleWhen: when("area", modbus.Holding, modbus.Input)},
						"unit":   {Type: "string", Default: "", Label: "Unit", Order: 9, Widget: registry.WidgetText, Placeholder: "kW"},
					},
				}},

				"timeoutMs": {Type: "number", Default: float64(1000), Min: base.FloatPtr(1), Label: "Wait for an answer", Group: "Requests", Order: 15, Widget: registry.WidgetDuration, Unit: "ms", Description: "Longer than the slowest answer of the device"},
				"retries":   {Type: "number", Default: float64(1), Min: base.FloatPtr(0), Max: base.FloatPtr(10), Label: "Repeats", Group: "Requests", Order: 16, Widget: registry.WidgetNumber, Description: "Of reads without an answer; writes are not repeated"},
				"pauseMs":   {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Label: "Pause before a request", Group: "Requests", Order: 17, Widget: registry.WidgetDuration, Unit: "ms", Description: "For devices that need time between requests"},
				"maxRegisters": {Type: "number", Default: float64(modbus.MaxReadRegisters), Min: base.FloatPtr(1), Max: base.FloatPtr(modbus.MaxReadRegisters), Label: "Registers per request", Group: "Requests", Order: 18, Widget: registry.WidgetNumber,
					Description: "At most; some devices allow fewer"},
				"gap": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Max: base.FloatPtr(modbus.MaxReadRegisters), Label: "Read across gaps of", Group: "Requests", Order: 19, Widget: registry.WidgetNumber,
					Description: "Unused addresses; fewer requests if the device allows it"},
				"multiple": {Type: "boolean", Default: false, Label: "Only functions 15 and 16", Group: "Requests", Order: 20, Widget: registry.WidgetBoolean,
					Description: "For devices that cannot write a single value (5 and 6)"},
			},
			Required: []string{"connection", "host", "serialport"},
		},
		Help: helpText,
		Icon: "cpu",
		Tags: []string{"config", "modbus", "rtu", "tcp", "plc", "sps", "meter", "register", "coil", "rs485", "industrial"},
	})
	if err != nil {
		panic(err)
	}
}

const helpText = `**A Modbus device and the values it has.** ` + "`modbus read` and `modbus write`" + ` use the values by their names.

- **Values**: copy them from the data sheet. Data sheets count in two ways: if the first register is 1 (often written 40001 for holding and 30001 for input registers), choose *First address* 1 and enter the number without the leading 4 or 3. If every value is off by one register, this choice is wrong.
- **Byte order**: if numbers of 32 bits are absurd and those of 16 bits are right, try *CDAB*.
- **Factor**: the value in the flow is the number in the device times the factor plus the offset. Writing goes the other way.
- **Unit**: use one Modbus device for each unit. Devices with the same address, or on the same serial port with the same settings, share one connection and take turns. With a TLS configuration each has its own.
- **Flows may write**: off until you allow it. Modbus itself has no login; whoever reaches the device can write. Every write is in the log of the server.
- **Wait for an answer**: on a serial line, an answer that comes later than this can be taken for that of the next request. A device that does not answer holds up the others on its line for this time.

Modbus TCP uses port 502, with TLS usually 802. The device must be released for flows (` + "`flows.network`" + `) if the server limits that.
`
