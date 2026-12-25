package base

import "github.com/GrimbiXcode/Go-RED/internal/registry"

// BufferProperty is the config property that turns the buffer of an output
// node on. The engine then puts a queue in front of the node
// (registry.NodeMetadata.Buffer).
const BufferProperty = "buffer"

// BufferHelp is the paragraph about the buffer in the help of a node.
const BufferHelp = "**Buffer.** *Keep messages on disk until they are sent* stores every message on the server first. If the other side is away, messages wait and are sent in order once it is back, also after a restart or a power failure. The status under the node says how many wait and why.\n\n" +
	"- A message can arrive twice: when the answer got lost, or after a crash.\n" +
	"- A message that is at fault itself is not repeated: it goes to `catch`, or to the failed messages if the flow keeps them, and the next one has its turn. So do messages beyond a limit.\n" +
	"- Messages behind the node have `msg.queue.at`, the time they came. A waiting `http in` request cannot be stored: answer it before.\n" +
	"- Turn the buffer off or delete the node only when it is empty. What is left is kept for seven days, in case the buffer comes back.\n\n"

// AddBuffer adds the settings of the buffer to the schema of an output node;
// order is the first free place. Several says that the user may choose how
// many messages are under way at a time.
func AddBuffer(s registry.Schema, order int, several bool) registry.Schema {
	on := &registry.Condition{Property: BufferProperty, Values: []string{"true"}}
	add := func(name string, p registry.Property) {
		p.Group, p.Order = "Buffer", order
		if name != BufferProperty {
			p.VisibleWhen = on
		}
		order++
		s.Properties[name] = p
	}
	add(BufferProperty, registry.Property{Type: "boolean", Default: false, Label: "Keep messages on disk until they are sent", Widget: registry.WidgetBoolean,
		Description: "They survive an outage and a restart, see Help"})
	if several {
		add("bufferParallel", registry.Property{Type: "number", Default: 1.0, Min: FloatPtr(1), Max: FloatPtr(100), Label: "Messages at a time", Widget: registry.WidgetNumber,
			Description: "More is faster, but the order can change"})
	}
	add("bufferAttempts", registry.Property{Type: "number", Default: 0.0, Min: FloatPtr(0), Label: "Attempts", Widget: registry.WidgetNumber,
		Description: "Then the message has failed. 0: until it works"})
	add("bufferMaxAgeMs", registry.Property{Type: "number", Default: 0.0, Min: FloatPtr(0), Label: "Give up after", Widget: registry.WidgetDuration, Unit: "ms",
		Description: "Age of a message. 0 means never"})
	add("bufferMessages", registry.Property{Type: "number", Default: 100000.0, Min: FloatPtr(1), Label: "Messages at most", Widget: registry.WidgetNumber})
	add("bufferMB", registry.Property{Type: "number", Default: 100.0, Min: FloatPtr(1), Label: "Size at most (MB)", Widget: registry.WidgetNumber})
	add("bufferFull", registry.Property{Type: "string", Default: "reject", Label: "When it is full", Widget: registry.WidgetSelect, Options: []registry.Option{
		{Value: "reject", Label: "Refuse new messages with an error"},
		{Value: "oldest", Label: "Give up the oldest"},
	}})
	return s
}

// Buffered reports whether the buffer is on.
func (c Config) Buffered() bool { return c.Bool(BufferProperty, false) }

// Buffer returns a function for registry.NodeMetadata.Buffer. parallel says how
// many messages may be under way at a time; nil leaves it to the user.
func Buffer(parallel func(Config) int) func(map[string]any) map[string]any {
	return func(config map[string]any) map[string]any {
		c := Config(config)
		if !c.Buffered() {
			return nil
		}
		several := c.Int("bufferParallel", 1)
		if parallel != nil {
			several = parallel(c)
		}
		return map[string]any{
			BufferProperty: true,
			"parallel":     float64(several),
			"attempts":     float64(c.Int("bufferAttempts", 0)),
			"maxAgeMs":     float64(c.Int64("bufferMaxAgeMs", 0)),
			"maxMessages":  float64(c.Int("bufferMessages", 100000)),
			"maxMB":        float64(c.Int("bufferMB", 100)),
			"full":         c.String("bufferFull", "reject"),
		}
	}
}
