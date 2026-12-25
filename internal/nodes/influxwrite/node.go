// Package influxwrite provides the "influxdb write" node: it stores the
// values of messages as points of a time series, many messages at a time if
// wanted. A message is done when InfluxDB has stored its points.
package influxwrite

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/influx"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/influxconnection"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/typedvalue"
)

// How a value is stored.
const (
	asIs      = "auto"
	asNumber  = "number"
	asInteger = "integer"
	asText    = "text"
)

const (
	timeAuto  = "auto"
	timeValue = "value"
	// timeName is the property of msg.payload with the time of a point.
	timeName = "time"
	// plainField is the field of a payload that is only a value.
	plainField = "value"
)

type item struct {
	name  string
	value typedvalue.Value
	as    string
}

// pending is a message whose points are not stored yet.
type pending struct {
	msg   registry.Msg
	lines []string
}

// Node holds the configuration and the messages that wait.
type Node struct {
	database    string
	measurement typedvalue.Value
	tags        []item
	fields      []item
	named       map[string]bool // the names of tags and fields
	others      bool
	timeFrom    string
	time        typedvalue.Value
	timeout     time.Duration
	reporter    base.Reporter
	held        base.Batch[pending]
	last        atomic.Int64 // the newest time given to a point, in nanoseconds
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.database, n.measurement, n.others = c.String("database", ""), base.ParseValue(config["measurement"]), c.Bool("others", true)
	n.timeFrom, n.time = c.String("timeFrom", timeAuto), base.ParseValue(config["time"])
	n.held.Size, n.held.Wait, n.timeout = c.Int("batch", 1), c.Duration("waitMs", time.Second), c.Duration("timeoutMs", 30*time.Second)
	n.held.Refused, n.held.Failed = influx.Refused, failed
	n.named = map[string]bool{timeName: true}
	switch {
	case n.database == "":
		return errors.New("influxdb write: a database is required")
	case strings.TrimSpace(n.measurement.Value) == "" && n.measurement.Type != typedvalue.TypeDate:
		return errors.New("influxdb write: a measurement is required")
	case n.held.Size < 1 || n.held.Wait <= 0 || n.timeout <= 0:
		return errors.New("influxdb write: the number of points and the times must be positive")
	case n.timeFrom != timeAuto && n.timeFrom != timeValue:
		return fmt.Errorf("influxdb write: unknown source %q for the time", n.timeFrom)
	}
	if err := n.measurement.Validate(); err != nil {
		return fmt.Errorf("influxdb write: the measurement: %w", err)
	}
	if n.timeFrom == timeValue {
		if err := n.time.Validate(); err != nil {
			return fmt.Errorf("influxdb write: the time: %w", err)
		}
	}
	var err error
	if n.tags, err = n.items(c.Slice("tags"), "tag"); err != nil {
		return err
	}
	if n.fields, err = n.items(c.Slice("fields"), "field"); err != nil {
		return err
	}
	if len(n.fields) == 0 && !n.others {
		return errors.New("influxdb write: a field is required")
	}
	return nil
}

func (n *Node) items(list []any, kind string) ([]item, error) {
	var items []item
	for _, raw := range list {
		properties, _ := raw.(map[string]any)
		c := base.Config(properties)
		it := item{name: strings.TrimSpace(c.String("name", "")), value: base.ParseValue(properties["value"]), as: c.String("as", asIs)}
		switch {
		case it.name == "":
			return nil, fmt.Errorf("influxdb write: a %s has no name", kind)
		case it.name == timeName:
			return nil, fmt.Errorf("influxdb write: a %s cannot have the name time", kind)
		case n.named[it.name]:
			return nil, fmt.Errorf("influxdb write: the name %q is there twice", it.name)
		case it.as != asIs && it.as != asNumber && it.as != asInteger && it.as != asText:
			return nil, fmt.Errorf("influxdb write: %s %s: unknown type %q", kind, it.name, it.as)
		}
		if err := it.value.Validate(); err != nil {
			return nil, fmt.Errorf("influxdb write: %s %s: %w", kind, it.name, err)
		}
		n.named[it.name] = true
		items = append(items, it)
	}
	return items, nil
}

// failed makes the error of a message. What InfluxDB refused it will refuse
// again, everything else somebody can repair.
func failed(err error) error {
	err = fmt.Errorf("influxdb write: %w", err)
	if influx.Refused(err) {
		return registry.Permanent(err)
	}
	return err
}

// ReceiveTimeout implements registry.TimeLimited.
func (n *Node) ReceiveTimeout() time.Duration { return n.timeout + 5*time.Second }

// Receive implements registry.InputNode.
func (n *Node) Receive(ctx context.Context, msg registry.Msg, out registry.Output) error {
	db, rt, err := influxconnection.Find(ctx, n.database)
	if err != nil {
		return failed(err)
	}
	lines, err := n.lines(ctx, db.Version(), msg)
	if err != nil {
		return registry.Permanent(failed(err))
	}
	if n.held.Size > 1 && len(lines) > 0 {
		return n.held.Add(ctx, pending{msg, lines}, len(lines))
	}
	if len(lines) > 0 {
		err = n.store(ctx, db, lines)
		n.report(rt, len(lines), err)
		if err != nil {
			return failed(err)
		}
	}
	out.Send(0, msg)
	return nil
}

// lines makes the points of a message: one for each element of an array in
// msg.payload, or one. For the values msg.payload is the element.
func (n *Node) lines(ctx context.Context, v influx.Version, msg registry.Msg) ([]string, error) {
	payloads, several := msg["payload"].([]any)
	if !several {
		payloads = []any{msg["payload"]}
	}
	came := n.came(ctx)
	lines := make([]string, len(payloads))
	stored := map[string]int{} // which element stores a field of a point
	one := make(registry.Msg, len(msg))
	for k, v := range msg {
		one[k] = v
	}
	for i, payload := range payloads {
		one["payload"] = payload
		point, err := n.point(ctx, one, came)
		if err == nil {
			lines[i], err = v.Line(point)
		}
		if err == nil && several {
			err = overwrites(stored, point, i)
		}
		if err != nil && several {
			err = fmt.Errorf("element %d: %w", i+1, err)
		}
		if err != nil {
			return nil, err
		}
	}
	return lines, nil
}

// overwrites is the error if element i replaces what one before it stores:
// InfluxDB would do that without a word.
func overwrites(stored map[string]int, p influx.Point, i int) error {
	point := fmt.Sprint(p.Time.UnixNano(), p.Series())
	for name := range p.Fields {
		key := point + " " + name
		if before, twice := stored[key]; twice {
			return fmt.Errorf("it has the same tags and the same time as element %d and would overwrite it", before+1)
		}
		stored[key] = i
	}
	return nil
}

// came is the time for points without one of their own. A message that comes
// again out of a queue or the buffer gets the same time again, so that its
// points replace the ones that may be stored. Two messages never get the same
// time, and a later message gets a later one: what came in the same
// millisecond is ordered by the number of the entry.
func (n *Node) came(ctx context.Context) time.Time {
	if entry, ok := registry.EntryOf(ctx); ok {
		return entry.At.Add(time.Duration(entry.ID % int64(time.Millisecond)))
	}
	for {
		last, now := n.last.Load(), max(time.Now().UnixNano(), n.last.Load()+1)
		if n.last.CompareAndSwap(last, now) {
			return time.Unix(0, now)
		}
	}
}

func (n *Node) point(ctx context.Context, msg registry.Msg, came time.Time) (influx.Point, error) {
	p := influx.Point{Tags: map[string]string{}, Fields: map[string]any{}, Time: came}
	valueOf, propertyOf := base.Resolvers(ctx, msg)
	// resolve returns nil for what is not there.
	resolve := func(v typedvalue.Value) (any, error) {
		if v.Type == typedvalue.TypeMsg {
			value, _ := (typedvalue.PropertyRef{Type: typedvalue.TypeMsg, Path: v.Value}).Get(propertyOf)
			return value, nil
		}
		return v.Resolve(valueOf)
	}
	name, err := resolve(n.measurement)
	if err != nil {
		return p, fmt.Errorf("the measurement: %w", err)
	}
	p.Measurement = base.ToString(name)
	properties, isObject := msg["payload"].(map[string]any)

	var at any
	if n.timeFrom == timeValue {
		if at, err = resolve(n.time); err == nil && at == nil {
			err = errors.New("there is none")
		}
	} else if at = properties[timeName]; at == nil {
		at = msg["timestamp"]
	}
	if err == nil && at != nil {
		p.Time, err = typedvalue.ToTime(at)
	}
	if err != nil {
		return p, fmt.Errorf("the time: %w", err)
	}

	for _, it := range n.tags {
		value, err := resolve(it.value)
		if err != nil {
			return p, fmt.Errorf("tag %s: %w", it.name, err)
		}
		p.Tags[it.name] = base.ToString(value)
	}
	add := func(name string, value any, as string) error {
		value, err := field(value, as)
		if err != nil {
			return fmt.Errorf("field %s: %w", name, err)
		}
		if value != nil {
			p.Fields[name] = value
		}
		return nil
	}
	for _, it := range n.fields {
		value, err := resolve(it.value)
		if err != nil {
			return p, fmt.Errorf("field %s: %w", it.name, err)
		}
		if err := add(it.name, value, it.as); err != nil {
			return p, err
		}
	}
	if !n.others {
		return p, nil
	}
	if !isObject {
		if len(n.fields) > 0 {
			return p, nil
		}
		return p, add(plainField, msg["payload"], asIs)
	}
	for name, value := range properties {
		if !n.named[name] {
			if err := add(name, value, asIs); err != nil {
				return p, err
			}
		}
	}
	return p, nil
}

// field converts a value, nil if there is nothing to store. A field keeps the
// type of its first value, so all numbers are floats unless said otherwise.
func field(value any, as string) (any, error) {
	if value == nil {
		return nil, nil
	}
	if t, ok := value.(time.Time); ok {
		value = t.UTC().Format(time.RFC3339Nano)
	}
	switch as {
	case asText:
		return base.ToString(value), nil
	case asInteger:
		if i, ok := value.(int64); ok {
			return i, nil
		}
		f, ok := base.ToReading(value)
		if !ok || f != math.Trunc(f) || math.Abs(f) > 1<<53 {
			return nil, fmt.Errorf("%s is not a whole number", base.Quoted(value))
		}
		return int64(f), nil
	case asNumber:
		f, ok := base.ToReading(value)
		if !ok {
			return nil, fmt.Errorf("%s is not a number", base.Quoted(value))
		}
		return f, nil
	}
	switch v := value.(type) {
	case bool, string:
		return v, nil
	}
	if f, ok := base.ToFloat(value); ok {
		return f, nil
	}
	return base.ToString(value), nil
}

func (n *Node) store(ctx context.Context, db *influxconnection.Node, lines []string) error {
	limited, cancel := context.WithTimeout(ctx, n.timeout)
	defer cancel()
	err := db.Write(limited, strings.Join(lines, "\n"))
	if err != nil && limited.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("no answer after %s; the points may have been stored: %w", n.timeout, context.DeadlineExceeded)
	}
	return err
}

func (n *Node) report(rt *registry.NodeRuntime, points int, err error) {
	n.reporter.Report(rt, fmt.Sprintf("%d points stored", points), err, influxconnection.Short(err))
}

// Start implements registry.Starter: it stores the points that wait.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	db, rt, err := influxconnection.Find(ctx, n.database)
	if err != nil {
		return failed(err)
	}
	influxconnection.WarnTarget(ctx, db)
	if n.held.Size == 1 {
		return nil
	}
	n.held.Store = func(ctx context.Context, batch []pending) error {
		var lines []string
		for _, p := range batch {
			lines = append(lines, p.lines...)
		}
		err := n.store(ctx, db, lines)
		if len(batch) == 1 || !influx.Refused(err) { // otherwise it is not the last word
			n.report(rt, len(lines), err)
		}
		return err
	}
	n.held.Stored = func(p pending) { out.Send(0, p.msg) }
	n.held.Run(ctx)
	return nil
}

// Close implements registry.Closeable.
func (n *Node) Close() error {
	n.held.Close()
	return nil
}
