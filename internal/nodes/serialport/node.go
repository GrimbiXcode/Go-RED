// Package serialport provides the "serial-port" config node: a serial port
// that the serial in, serial out and serial request nodes share, also
// across flows. It is opened at deploy and opened again when it is lost.
package serialport

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Port is implemented by serial-port nodes (this package's Node).
type Port interface {
	// Listen reports the state of the port to rt and every message it
	// receives to data (nil: only the state), until ctx ends.
	Listen(ctx context.Context, rt *registry.NodeRuntime, data func(payload any))
	// Write sends payload, with the configured characters added.
	Write(ctx context.Context, payload any) error
	// Request writes payload and waits for the next message. ok is false
	// after timeout (0: the configured one); payload is then what came so
	// far, or nil.
	Request(ctx context.Context, payload any, timeout time.Duration) (answer any, ok bool, err error)
	// Control applies msg.baudrate and msg.flush, if they are there.
	Control(msg registry.Msg) error
	// Path is the name of the port.
	Path() string
}

// Find returns the config node id of a node's runtime.
func Find(ctx context.Context, id string) (Port, *registry.NodeRuntime, error) {
	rt, ok := base.Runtime(ctx)
	if !ok {
		return nil, nil, fmt.Errorf("no runtime available")
	}
	node, _ := rt.GetNode(id)
	port, ok := node.(Port)
	if !ok {
		return nil, nil, fmt.Errorf("serial port config node %q not found", id)
	}
	return port, rt, nil
}

// Node holds the configuration and the shared port.
type Node struct {
	timeout time.Duration
	line    *line
}

// SetConfig implements registry.Node: it validates the configuration and
// begins to open the port.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	end := `\n`
	if c.Has("newline") { // an empty one makes every byte a message
		end = base.ToString(orDefault(config["newline"], ""))
	}
	s := Settings{
		Path: strings.TrimSpace(c.String("serialport", "")), Baud: c.Int("serialbaud", 57600), DataBits: c.Int("databits", 8),
		Parity: strings.ToLower(c.String("parity", "none")), StopBits: base.ToString(orDefault(config["stopbits"], "1")),
		DTR: c.String("dtr", "none"), RTS: c.String("rts", "none"),
		Split: c.String("out", SplitChar), End: end, WaitFor: c.String("waitfor", ""),
		Append: c.String("addchar", ""), Binary: c.String("bin", "false") == "bin",
	}
	switch s.Append { // older Node-RED flows: whether to add the split character
	case "true":
		s.Append = s.End
	case "false":
		s.Append = ""
	}
	_, parity := parities[s.Parity]
	_, stop := stopBits[s.StopBits]
	switch {
	case s.Path == "":
		return fmt.Errorf("serial-port: a port is required")
	case s.Baud <= 0:
		return fmt.Errorf("serial-port: baud rate %d is not valid", s.Baud)
	case s.DataBits < 5 || s.DataBits > 8:
		return fmt.Errorf("serial-port: %d data bits are not possible", s.DataBits)
	case !parity:
		return fmt.Errorf("serial-port: unknown parity %q", s.Parity)
	case !stop:
		return fmt.Errorf("serial-port: %s stop bits are not possible", s.StopBits)
	case s.Split != SplitChar && s.Split != SplitTime && s.Split != SplitInterbyte && s.Split != SplitCount:
		return fmt.Errorf("serial-port: unknown way to split %q", s.Split)
	}
	n.timeout = c.Duration("responsetimeout", 10*time.Second)
	if n.timeout <= 0 {
		n.timeout = 10 * time.Second
	}
	n.line = acquire(s)
	return nil
}

func orDefault(v, def any) any {
	if v == nil || v == "" {
		return def
	}
	return v
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	if n.line != nil {
		n.line.release()
		n.line = nil
	}
	return nil
}

// Path implements Port.
func (n *Node) Path() string { return n.line.settings.Path }

// Listen implements Port.
func (n *Node) Listen(ctx context.Context, rt *registry.NodeRuntime, data func(any)) {
	s := &subscription{state: func(err error) {
		switch {
		case ctx.Err() != nil:
		case err == nil:
			rt.Status(registry.Status{Fill: "green", Shape: "dot", Text: "connected"})
		case err == errConnecting:
			rt.Status(registry.Status{Fill: "yellow", Shape: "ring", Text: "connecting"})
		default:
			rt.Status(registry.Status{Fill: "red", Shape: "ring", Text: "not connected: " + err.Error()})
		}
	}}
	if data != nil {
		s.data = func(message []byte) {
			if ctx.Err() == nil {
				data(n.payload(message))
			}
		}
	}
	defer n.line.subscribe(s)()
	<-ctx.Done()
}

func (n *Node) payload(message []byte) any {
	if n.line.settings.Binary {
		return append([]byte(nil), message...) // every reader gets its own
	}
	return string(message)
}

// encode is what goes over the line for payload.
func (n *Node) encode(payload any) ([]byte, error) {
	var data []byte
	switch v := payload.(type) {
	case []byte:
		data = append(data, v...)
	case map[string]any, []any:
		encoded, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		data = encoded
	default:
		data = []byte(base.ToString(v))
	}
	return append(data, parseChars(n.line.settings.Append)...), nil
}

// Write implements Port.
func (n *Node) Write(ctx context.Context, payload any) error {
	data, err := n.encode(payload)
	if err != nil {
		return err
	}
	return n.line.write(ctx, data)
}

// Request implements Port.
func (n *Node) Request(ctx context.Context, payload any, timeout time.Duration) (any, bool, error) {
	data, err := n.encode(payload)
	if err != nil {
		return nil, false, err
	}
	if timeout <= 0 {
		timeout = n.timeout
	}
	answer, ok, err := n.line.request(ctx, data, timeout)
	if err != nil || answer == nil {
		return nil, ok, err
	}
	return n.payload(answer), ok, nil
}

// Control implements Port.
func (n *Node) Control(msg registry.Msg) error {
	baud, setBaud := msg["baudrate"]
	flush := msg["flush"] == true
	if !setBaud && !flush {
		return nil
	}
	dev, err := n.line.device()
	if err != nil {
		return err
	}
	if setBaud {
		rate, ok := base.ToInt(baud)
		if !ok || rate <= 0 {
			return fmt.Errorf("msg.baudrate is not a baud rate")
		}
		if err := dev.SetBaud(rate); err != nil {
			return err
		}
	}
	if flush {
		return dev.Flush()
	}
	return nil
}

func init() {
	level := []registry.Option{{Value: "none", Label: "Leave as it is"}, {Value: "high", Label: "High"}, {Value: "low", Label: "Low"}}
	sel := func(label, group string, order int, def string, options ...registry.Option) registry.Property {
		return registry.Property{Type: "string", Label: label, Group: group, Order: order, Widget: registry.WidgetSelect, Default: def, Options: options}
	}
	text := func(label, group string, order int, def, description string) registry.Property {
		return registry.Property{Type: "string", Label: label, Group: group, Order: order, Widget: registry.WidgetText, Default: def, Description: description}
	}
	path := text("Port", "Connection", 1, "", "For example /dev/ttyUSB0 or COM3")
	path.Placeholder = "/dev/ttyUSB0"
	err := registry.GetGlobalRegistry().RegisterFactory("serial-port", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "serial-port",
		Type:        "serial-port",
		Name:        "Serial Port",
		Description: "A serial port, shared by serial nodes",
		Category:    "config",
		Icon:        "cable",
		Tags:        []string{"serial", "uart", "rs232", "usb"},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"serialport": path,
				"serialbaud": {Type: "number", Label: "Baud rate", Group: "Connection", Order: 2, Widget: registry.WidgetNumber, Default: 57600.0, Min: base.FloatPtr(1)},
				"databits":   {Type: "number", Label: "Data bits", Group: "Connection", Order: 3, Widget: registry.WidgetNumber, Default: 8.0, Min: base.FloatPtr(5), Max: base.FloatPtr(8)},
				"parity": sel("Parity", "Connection", 4, "none", registry.Option{Value: "none", Label: "None"}, registry.Option{Value: "even", Label: "Even"},
					registry.Option{Value: "odd", Label: "Odd"}, registry.Option{Value: "mark", Label: "Mark"}, registry.Option{Value: "space", Label: "Space"}),
				"stopbits": sel("Stop bits", "Connection", 5, "1", registry.Option{Value: "1", Label: "1"}, registry.Option{Value: "1.5", Label: "1.5"}, registry.Option{Value: "2", Label: "2"}),
				"dtr":      sel("DTR", "Connection", 6, "none", level...),
				"rts":      sel("RTS", "Connection", 7, "none", level...),
				"waitfor":  text("Start at", "Input", 8, "", "Ignore everything until this character arrives; empty begins at once"),
				"out": sel("Split input", "Input", 9, SplitChar, registry.Option{Value: SplitChar, Label: "On a character"}, registry.Option{Value: SplitTime, Label: "Some time after the first byte"},
					registry.Option{Value: SplitInterbyte, Label: "After a silence"}, registry.Option{Value: SplitCount, Label: "Into fixed lengths"}),
				"newline":         text("At", "Input", 10, `\n`, `The character (\n, \r, \t, 0x0a), the time in ms, or the number of bytes`),
				"bin":             sel("Deliver", "Input", 11, "false", registry.Option{Value: "false", Label: "Text"}, registry.Option{Value: "bin", Label: "Binary buffers"}),
				"addchar":         text("Add to output", "Output", 12, "", `Characters added to every message that is written, for example \n`),
				"responsetimeout": {Type: "number", Label: "Request timeout", Group: "Request", Order: 13, Widget: registry.WidgetDuration, Unit: "ms", Default: 10000.0, Min: base.FloatPtr(1)},
			},
			Required: []string{"serialport"},
		},
		Help: "**A serial port.** Nodes with the same settings share it, also in different flows. A port that is missing or unplugged is tried again every 5 seconds.\n\nThe server's user needs access to the device (on Linux usually the group `dialout`).",
	})
	if err != nil {
		panic(err)
	}
}
