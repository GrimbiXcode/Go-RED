package httpresponse

import (
	"fmt"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]interface{}) error {
	c := base.Config(config)
	n.StatusCode = c.Int("statusCode", 0)
	if n.StatusCode != 0 && !validStatus(n.StatusCode) {
		return fmt.Errorf("http response: the status code must be from 200 to 599, or 0")
	}
	n.Send = c.String("send", SendPayload)
	switch n.Send {
	case SendPayload, SendFile, SendStream, SendEvents:
	default:
		return fmt.Errorf("http response: unknown kind of answer %q", n.Send)
	}
	n.Protection = c.String("protection", ProtectStandard)
	switch n.Protection {
	case ProtectStandard, ProtectData, ProtectPage, ProtectOff:
	default:
		return fmt.Errorf("http response: unknown protection %q", n.Protection)
	}
	n.Headers = map[string]string{}
	for name, value := range c.Map("headers") {
		n.Headers[name] = base.ToString(value)
		if err := setHeader(map[string][]string{}, name, n.Headers[name]); err != nil {
			return fmt.Errorf("http response: %w", err)
		}
	}
	n.Cookies = nil
	for _, raw := range c.Slice("cookies") {
		item, _ := raw.(map[string]any)
		cookie := base.Config(item)
		own := Cookie{Name: cookie.String("name", ""), Value: base.ParseValue(item["value"]), Days: cookie.Float("days", 0), Scripts: cookie.Bool("scripts", false)}
		if own.Name == "" || own.Value.Type == "" {
			return fmt.Errorf("http response: a cookie needs a name and a value")
		}
		if own.Days < 0 {
			return fmt.Errorf("http response: a cookie cannot be kept for less than 0 days")
		}
		n.Cookies = append(n.Cookies, own)
	}
	n.SaveAs = base.ParseValue(config["saveAs"])
	n.File, n.Folder, n.SendFirst = typedvalue.Value{}, "", false
	switch n.Send {
	case SendFile:
		n.Folder = c.String("folder", "")
		if n.File = base.ParseValue(config["file"]); n.File.Type == "" {
			n.File = typedvalue.Value{Type: typedvalue.TypeMsg, Value: "filename"}
		}
		if n.Folder == "" && n.File.Type == typedvalue.TypeString && n.File.Value == "" {
			return fmt.Errorf("http response: the file is missing")
		}
	case SendEvents:
		n.SendFirst = c.Bool("sendFirst", false)
	}
	return nil
}

func when(kinds ...string) *registry.Condition {
	return &registry.Condition{Property: "send", Values: kinds}
}

func init() {
	const browser = "Browsers"
	values := &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "str"}
	err := registry.GetGlobalRegistry().RegisterFactory("http response", func() registry.Node {
		return &Node{}
	}, registry.NodeMetadata{
		ID:          "http response",
		Type:        "http response",
		Name:        "HTTP response",
		Description: "Answers the request of an HTTP in node",
		Category:    "network",
		Inputs: []registry.Port{
			{ID: "input", Name: "Input", Description: "Message carrying a pending HTTP request", Required: true},
		},
		Outputs: []registry.Port{
			{ID: "output", Name: "Output", Description: "Message after the response was sent", Required: true},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"send": {Type: "string", Default: SendPayload, Label: "Answer with", Order: 1, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: SendPayload, Label: "msg.payload"},
					{Value: SendFile, Label: "A file"},
					{Value: SendStream, Label: "Several messages, piece by piece"},
					{Value: SendEvents, Label: "Live events (server-sent events)"},
				}},
				"file": {Type: "object", Default: map[string]any{"type": "msg", "path": "filename"}, Label: "File", Order: 2, Widget: registry.WidgetTypedInput, TypedInput: values, VisibleWhen: when(SendFile)},
				"folder": {Type: "string", Default: "", Label: "Only from this folder", Placeholder: "public", Order: 3, Widget: registry.WidgetText, VisibleWhen: when(SendFile),
					Description: "Needed if the name comes from the client"},
				"sendFirst": {Type: "boolean", Default: false, Label: "Greet with msg.payload", Order: 4, Widget: registry.WidgetBoolean, VisibleWhen: when(SendEvents),
					Description: "The message that connects a client is its first event"},
				"statusCode": {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Max: base.FloatPtr(599), Label: "Status code", Order: 5, Widget: registry.WidgetNumber,
					Description: "0 = msg.statusCode, else 200"},
				"headers": {Type: "object", Default: map[string]any{}, Label: "Headers", Order: 6, Widget: registry.WidgetKeyValue,
					Description: "Win over those in msg.headers"},
				"saveAs": {Type: "object", Default: map[string]any{"type": "str", "value": ""}, Label: "Download as", Group: browser, Order: 7, Widget: registry.WidgetTypedInput, TypedInput: values,
					VisibleWhen: when(SendPayload, SendFile, SendStream), Description: "A file name; empty: shown in the browser"},
				"protection": {Type: "string", Default: ProtectStandard, Label: "Protection", Group: browser, Order: 8, Widget: registry.WidgetSelect, Options: []registry.Option{
					{Value: ProtectStandard, Label: "Standard"},
					{Value: ProtectData, Label: "Data: never a page, never stored"},
					{Value: ProtectPage, Label: "Page: not inside other websites"},
					{Value: ProtectOff, Label: "None"},
				}},
				"cookies": {Type: "array", Default: []any{}, Label: "Cookies", Group: browser, Order: 9, Widget: registry.WidgetList,
					Description: "An empty value deletes the cookie",
					Items: &registry.Schema{Properties: map[string]registry.Property{
						"name":    {Type: "string", Default: "", Label: "Name", Order: 1, Widget: registry.WidgetText, Placeholder: "session"},
						"value":   {Type: "object", Default: map[string]any{"type": "msg", "path": "payload"}, Label: "Value", Order: 2, Widget: registry.WidgetTypedInput, TypedInput: &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "msg"}},
						"days":    {Type: "number", Default: float64(0), Min: base.FloatPtr(0), Label: "Keep for days", Order: 3, Widget: registry.WidgetNumber},
						"scripts": {Type: "boolean", Default: false, Label: "Scripts may read it", Order: 4, Widget: registry.WidgetBoolean},
					}}},
			},
		},
		Help: helpText,
		Icon: "reply",
		Tags: []string{"network", "http", "server", "response", "file", "download", "cookie", "header", "stream", "sse", "events"},
	})
	if err != nil {
		panic(err)
	}
}

const helpText = "**Answers a request** received by an `http in` node. Text goes out as plain text and everything else as JSON, unless a header `Content-Type` says otherwise; for a web page enter `Content-Type: text/html; charset=utf-8` under *Headers*. `msg.headers` are added to the answer, and `msg.statusCode` counts if the node has none.\n\n" +
	"**A file** is sent as it is, also a large one; players and downloads can continue in the middle. A whole folder: `http in` with the path `/files/*`, here the file `msg.req.params[\"0\"]` and the folder. *Only from this folder* keeps the client from asking for others; hidden files do not exist, and a path that ends with `/` is its `index.html`. A file that is not there is answered with 404. " + base.FilesHelp + "\n\n" +
	"**Several messages, piece by piece**: each message that carries the request sends its payload at once, objects as one line of JSON each. The answer ends with the last one of a sequence (`msg.parts`) or with `msg.complete`. A pause longer than the response timeout of `http in` breaks it off, so that nobody takes a part for the whole. For the lines of a file or the parts of a `split`, the messages must keep all properties of the request.\n\n" +
	"**Live events**: a request connects the client and stays open. Every message that does not come from a request goes to all clients, for example new values from `mqtt in`; the browser reads them with `new EventSource(address)`. `msg.event` is the name of the event and `msg.eventId` its ID. A client that is too slow is disconnected and connects again by itself. The credentials of a client are checked again while it is connected.\n\n" +
	"**Protection.** *Standard* keeps browsers from guessing another content type. *Data* is for interfaces: whatever the answer contains, it is never a page that runs. *Page* keeps other websites from showing the page inside of theirs.\n\n" +
	"**Cookies** also come from `msg.cookies`: a name and its value, or `{value, maxAge, path, domain, httpOnly, secure, sameSite}`; `null` deletes one. Scripts of a page cannot read them, and other websites do not send them, unless you allow it. `http in` has the cookies of a request in `msg.req.cookies`."
