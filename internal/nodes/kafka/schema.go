package kafka

import (
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func clusterProperty() registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "Cluster", Order: 1, Widget: registry.WidgetNodeSelect, NodeTypes: []string{configType}}
}

func register(meta registry.NodeMetadata, factory registry.NodeFactory) {
	meta.ID = meta.Type
	if err := registry.GetGlobalRegistry().RegisterFactory(meta.Type, factory, meta); err != nil {
		panic(err)
	}
}

func init() {
	register(registry.NodeMetadata{
		Type: "kafka in", Name: "Kafka in", Description: "Receives the messages of Kafka topics", Category: "network", Icon: "radio-tower",
		Tags:    []string{"kafka", "consume", "consumer", "stream", "event", "topic", "broker", "redpanda"},
		Inputs:  []registry.Port{},
		Outputs: []registry.Port{{ID: "output", Name: "Output", Description: "One message per message received", Required: true}},
		ConfigSchema: registry.Schema{Required: []string{"cluster", "topics", "group"}, Properties: base.AddConfirmation(map[string]registry.Property{
			"cluster": clusterProperty(),
			"topics":  {Type: "array", Default: []any{}, Label: "Topics", Order: 2, Widget: registry.WidgetStringList, Placeholder: "orders"},
			"group":   {Type: "string", Default: "", Label: "Group", Order: 3, Widget: registry.WidgetText, Placeholder: "go-red-orders", Description: "Kafka remembers for each group how far it is"},
			"start": {Type: "string", Default: startNew, Label: "A new group begins with", Order: 4, Widget: registry.WidgetSelect, Options: []registry.Option{
				{Value: startNew, Label: "Messages from now on"}, {Value: startAll, Label: "The oldest message there is"}}},
			"datatype": base.DataTypeProperty(5),
		}, 6, base.ConfirmNext, "What is not done comes again after a crash")},
		Help: "**Receives messages from Kafka.** `msg.payload` is the content, `msg.key` the key if there is one, `msg.headers` an object with the headers, and `msg.topic`, `msg.partition`, `msg.offset` and `msg.timestamp` (ms) say where and when it was written. A message without content, which removes a key from a compacted topic, has `null` as payload.\n\n" +
			"**Group.** Kafka stores for a group what is done, so the node goes on there after a stop. Several servers with the same group share the partitions of a topic: each message goes to one of them, and if one fails the others take over. After a crash that takes up to twelve seconds, also for the server itself when it is back. Give flows that each need all messages groups of their own.\n\n" +
			"**When a message is done.** As standard when the next node is through with it; with a `queue` there the message is safe on disk. If several nodes work on it, choose the last one, which must get the message with `msg._kafka`. Kafka stores one place for a partition, so a message that takes long holds back those behind it: after a crash they come again, too. Give the target a key, or put `deduplicate` behind this node.\n\n" +
			"A message on which a node fails is done as well; `catch` nodes and the failed messages of the flow have it. The node works on 1000 messages at most.\n\n" +
			"**Order.** Kafka keeps the order within a partition, and so does this node.\n\n" + base.NetworkHelp,
	}, func() registry.Node { return &In{} })

	register(registry.NodeMetadata{
		Type: "kafka out", Name: "Kafka out", Description: "Writes messages to a Kafka topic", Category: "network", Icon: "radio",
		Tags:    []string{"kafka", "produce", "producer", "stream", "event", "topic", "broker", "redpanda"},
		Inputs:  []registry.Port{{ID: "input", Name: "Input", Description: "Message to write", Required: true}},
		Outputs: []registry.Port{{ID: "output", Name: "Output", Description: "The message, once the brokers have it"}},
		// The client keeps the order of many at a time.
		Buffer: base.Buffer(func(base.Config) int { return 100 }),
		ConfigSchema: base.AddBuffer(registry.Schema{Required: []string{"cluster"}, Properties: map[string]registry.Property{
			"cluster": clusterProperty(),
			"topic":   {Type: "string", Default: "", Label: "Topic", Order: 2, Widget: registry.WidgetText, Placeholder: "msg.topic"},
			"key": {Type: "object", Default: map[string]any{"type": "msg", "path": "key"}, Label: "Key", Order: 3, Widget: registry.WidgetTypedInput,
				TypedInput: &registry.TypedInputOptions{Types: registry.ValueTypes, Default: "msg"}, Description: "Messages with the same key keep their order"},
		}}, 4, false),
		Help: "**Writes `msg.payload` to a topic.** Leave the topic empty to use `msg.topic`. Text and buffers are written as they are, everything else as JSON, and `null` as a message without content, which removes the key from a compacted topic. `msg.headers` is an object; an array has several values of one name.\n\n" +
			"**Key.** Messages with the same key go to the same partition, which keeps their order; without a key Kafka spreads them. For machine data the name of the machine is a good key. Other programs that use the standard rule find the same partition.\n\n" +
			"The message goes on when all brokers that keep a copy have it. If that takes longer than the time limit of the cluster it is an error; the message may have arrived all the same.\n\n" + base.BufferHelp + base.NetworkHelp,
	}, func() registry.Node { return &Out{} })

	login := &registry.Condition{Property: "login", Values: []string{loginPlain, loginSHA256, loginSHA512}}
	register(registry.NodeMetadata{
		Type: configType, Name: "Kafka cluster", Description: "The brokers of a Kafka cluster", Category: "config", Icon: "server",
		Tags: []string{"config", "kafka", "broker", "cluster", "redpanda", "event hubs"},
		ConfigSchema: registry.Schema{Required: []string{"brokers"}, Properties: map[string]registry.Property{
			"brokers":      {Type: "array", Default: []any{}, Label: "Brokers", Order: 1, Widget: registry.WidgetStringList, Placeholder: "kafka1.example.com:9092", Description: "One that answers is enough"},
			"tls":          tlsconfig.Property(2),
			"login":        {Type: "string", Default: loginNone, Label: "Login", Order: 3, Widget: registry.WidgetSelect, Options: []registry.Option{{Value: loginNone, Label: "None, or the certificate"}, {Value: loginSHA512, Label: "SCRAM-SHA-512"}, {Value: loginSHA256, Label: "SCRAM-SHA-256"}, {Value: loginPlain, Label: "PLAIN"}}},
			"user":         {Type: "string", Default: "", Label: "User", Order: 4, Widget: registry.WidgetText, VisibleWhen: login},
			"password":     {Type: "string", Default: "", Label: "Password", Order: 5, Widget: registry.WidgetCredential, VisibleWhen: login},
			"clientId":     {Type: "string", Default: "", Label: "Client ID", Order: 6, Widget: registry.WidgetText, Placeholder: "go-red", Description: "The brokers name it in their logs and limits"},
			"timeoutMs":    {Type: "number", Default: 10000.0, Min: base.FloatPtr(1000), Label: "Time limit for writing", Order: 7, Widget: registry.WidgetDuration, Unit: "ms"},
			"createTopics": {Type: "boolean", Default: false, Label: "Let the brokers create missing topics", Order: 8, Widget: registry.WidgetBoolean, Description: "Only when writing, and if they allow it"},
		}},
		Help: "**A Kafka cluster for `kafka in` and `kafka out`**, also Redpanda and other servers with the same protocol.\n\n" +
			"**Brokers.** The node asks one of them for all others and then connects to the addresses that the cluster names, not to those entered here. If the connection fails although the address is right, look at `advertised.listeners` of the brokers. If the server limits where flows connect to, all of these addresses must be allowed.\n\n" +
			"**Security.** Choose a TLS configuration, or everything can be read on the way, with *PLAIN* also the password. A login with a client certificate is part of the TLS configuration. Kerberos and OAuth are not supported.\n\n" + base.NetworkHelp,
	}, func() registry.Node { return &Cluster{} })
}
