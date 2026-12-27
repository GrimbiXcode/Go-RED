package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/tracing"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// Out is the "kafka out" node.
type Out struct {
	Cluster string
	Topic   string // empty: msg.topic
	Key     typedvalue.Value
}

// SetConfig implements registry.Node.
func (n *Out) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Cluster, n.Topic = c.String("cluster", ""), strings.TrimSpace(c.String("topic", ""))
	n.Key = typedvalue.Value{Type: typedvalue.TypeMsg, Value: "key"}
	if c.Has("key") {
		n.Key = base.ParseValue(config["key"])
	}
	if n.Cluster == "" {
		return errors.New("kafka out: a cluster is required")
	}
	if n.Topic != "" {
		if err := checkTopic(n.Topic); err != nil {
			return fmt.Errorf("kafka out: %w", err)
		}
	}
	if err := n.Key.Validate(); err != nil {
		return fmt.Errorf("kafka out: key: %w", err)
	}
	return nil
}

// checkTopic knows the rule of the brokers.
func checkTopic(topic string) error {
	if topic == "" || topic == "." || topic == ".." || len(topic) > 249 || strings.ContainsFunc(topic, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-')
	}) {
		return fmt.Errorf("%q cannot be the name of a topic: letters, digits, dots, - and _ are allowed", topic)
	}
	return nil
}

// Receive implements registry.InputNode: the message goes on when the brokers
// have it.
func (n *Out) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	cluster, _, err := find(ctx, n.Cluster)
	if err != nil {
		return fmt.Errorf("kafka out: %w", err)
	}
	record, err := n.record(ctx, msg)
	if err != nil {
		return registry.Permanent(fmt.Errorf("kafka out: %w", err))
	}
	client, l, err := cluster.writer()
	if err != nil {
		return fmt.Errorf("kafka out: %w", err)
	}
	result := make(chan error, 1)
	client.Produce(ctx, record, func(_ *kgo.Record, err error) { result <- err })
	registry.AllowNext(ctx) // the client keeps the order
	if err = <-result; err == nil {
		out.Send(0, msg)
		return nil
	}
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, kerr.MessageTooLarge), errors.Is(err, kerr.RecordListTooLarge), errors.Is(err, kerr.InvalidRecord), errors.Is(err, kerr.InvalidTimestamp):
		return registry.Permanent(fmt.Errorf("kafka out: topic %q: %w", record.Topic, err))
	case errors.As(err, new(*kerr.Error)):
		err = topicError(record.Topic, err)
	default:
		err = cluster.why(ctx, client, l, err)
	}
	return fmt.Errorf("kafka out: %w", err)
}

func (n *Out) record(ctx context.Context, msg registry.Msg) (*kgo.Record, error) {
	r := &kgo.Record{Topic: n.Topic}
	if r.Topic == "" {
		r.Topic, _ = msg["topic"].(string)
		if r.Topic == "" {
			return nil, errors.New("no topic is set and msg.topic is empty")
		}
		if err := checkTopic(r.Topic); err != nil {
			return nil, err
		}
	}
	payload, ok := msg["payload"]
	if !ok {
		return nil, errors.New("there is no msg.payload")
	}
	var err error
	if r.Value, err = encode(payload); err != nil {
		return nil, fmt.Errorf("msg.payload: %w", err)
	}
	if n.Key.Type != typedvalue.TypeString || n.Key.Value != "" {
		key, err := n.Key.Resolve(base.Resolver(ctx, msg))
		if err != nil {
			return nil, fmt.Errorf("key: %w", err)
		}
		if r.Key, err = encode(key); err != nil {
			return nil, fmt.Errorf("key: %w", err)
		}
	}
	if r.Headers, err = headers(msg["headers"]); err != nil {
		return nil, err
	}
	if trace := registry.Traceparent(msg); trace != "" {
		// One in msg.headers is of a step before.
		r.Headers = slices.DeleteFunc(r.Headers, func(h kgo.RecordHeader) bool { return h.Key == traceHeader })
		r.Headers = append(r.Headers, kgo.RecordHeader{Key: traceHeader, Value: []byte(trace)})
	}
	span := registry.SpanOf(ctx)
	span.SetKind(tracing.Producer)
	span.Set("messaging.system", "kafka")
	span.Set("messaging.destination.name", r.Topic)
	return r, nil
}

// traceHeader tells the step of a trace the message comes from.
const traceHeader = "traceparent"

// encode makes the bytes of a payload, a key or a header. Without a value
// there are none, which is something else than an empty text for Kafka.
func encode(v any) ([]byte, error) {
	switch v := v.(type) {
	case nil:
		return nil, nil
	case []byte:
		if v == nil {
			return []byte{}, nil
		}
		return v, nil
	case string:
		return []byte(v), nil
	default:
		return json.Marshal(v)
	}
}

// headers takes an object; an array has several values of one name.
func headers(v any) ([]kgo.RecordHeader, error) {
	if v == nil {
		return nil, nil
	}
	object, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("msg.headers must be an object")
	}
	names := make([]string, 0, len(object))
	for name := range object {
		names = append(names, name)
	}
	slices.Sort(names)
	var list []kgo.RecordHeader
	for _, name := range names {
		values, several := object[name].([]any)
		if !several {
			values = []any{object[name]}
		}
		for _, value := range values {
			data, err := encode(value)
			if err != nil {
				return nil, fmt.Errorf("msg.headers.%s: %w", name, err)
			}
			list = append(list, kgo.RecordHeader{Key: name, Value: data})
		}
	}
	return list, nil
}
