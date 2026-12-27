package kafka

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The values of In.Start.
const (
	startNew = "new"
	startAll = "all"
)

const (
	// keyToken is the property that finds a message again for base.Tracker.
	keyToken = "_kafka"
	// maxOpen is how many messages the flow may work on.
	maxOpen = 1000
	// pollSize is how many are taken from the client at a time.
	pollSize = 200
	// commitEvery is how often the brokers are told what is done.
	commitEvery = time.Second
	// handOver is how long a partition that goes to another member waits for
	// the messages under way.
	handOver = 5 * time.Second
	// sessionTimeout is how long the group keeps the partitions of a member
	// that has crashed, also for the same server after its start.
	sessionTimeout = 12 * time.Second
	// leaveWait bounds the farewell at a stop, leaveWaitOffline without a
	// connection.
	leaveWait        = 5 * time.Second
	leaveWaitOffline = time.Second
	checkEvery       = 15 * time.Second
	checkAgain       = 3 * time.Second
)

// In is the "kafka in" node.
type In struct {
	Cluster  string
	Topics   []string
	Group    string
	StartAt  string
	Datatype string
	base.Confirmation

	tracker *base.Tracker // nil with base.ConfirmTaken
}

// SetConfig implements registry.Node.
func (n *In) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Cluster, n.Topics, n.Group = c.String("cluster", ""), base.TrimmedList(c.StringSlice("topics")), strings.TrimSpace(c.String("group", ""))
	n.StartAt, n.Datatype = c.String("start", startNew), c.String("datatype", base.DataAuto)
	n.Confirmation = base.ReadConfirmation(c, base.ConfirmNext)
	switch {
	case n.Cluster == "":
		return errors.New("kafka in: a cluster is required")
	case len(n.Topics) == 0:
		return errors.New("kafka in: a topic is required")
	case n.Group == "":
		return errors.New("kafka in: the name of a group is required")
	case n.StartAt != startNew && n.StartAt != startAll:
		return fmt.Errorf("kafka in: unknown start %q", n.StartAt)
	case !base.ValidDataType(n.Datatype):
		return fmt.Errorf("kafka in: unknown payload type %q", n.Datatype)
	}
	for _, topic := range n.Topics {
		if err := checkTopic(topic); err != nil {
			return fmt.Errorf("kafka in: %w", err)
		}
	}
	if err := n.Confirmation.Validate(); err != nil {
		return fmt.Errorf("kafka in: %w", err)
	}
	return nil
}

// Open implements registry.Opener.
func (n *In) Open(rt *registry.NodeRuntime) error {
	if n.Confirm != base.ConfirmTaken {
		n.tracker = base.NewTracker("kafka in", keyToken, n.Confirmation, rt)
	}
	return nil
}

// Start implements registry.Starter: it sends one message per record until
// ctx ends.
func (n *In) Start(ctx context.Context, out registry.Output) error {
	cluster, rt, err := find(ctx, n.Cluster)
	if err != nil {
		return fmt.Errorf("kafka in: %w", err)
	}
	m := &member{node: n, rt: rt, partitions: map[partitionID]*partition{}, free: make(chan struct{}, maxOpen)}
	start := kgo.NewOffset().AtEnd()
	if n.StartAt == startAll {
		start = kgo.NewOffset().AtStart()
	}
	client, l, err := cluster.client(
		kgo.ConsumerGroup(n.Group),
		kgo.SessionTimeout(sessionTimeout),
		kgo.ConsumeTopics(n.Topics...),
		kgo.ConsumeStartOffset(start),
		// The place of the group no longer exists: the oldest there is.
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.FetchIsolationLevel(kgo.ReadCommitted()),
		kgo.FetchMaxBytes(16<<20),
		kgo.AutoCommitMarks(),
		kgo.AutoCommitInterval(commitEvery),
		kgo.AutoCommitCallback(m.committed),
		kgo.BlockRebalanceOnPoll(),
		kgo.OnPartitionsAssigned(m.assigned),
		kgo.OnPartitionsRevoked(m.revoked),
		kgo.OnPartitionsLost(m.lost),
	)
	if err != nil {
		return fmt.Errorf("kafka in: %w", err)
	}
	m.client, m.link = client, l

	watched := make(chan struct{})
	go func() {
		defer close(watched)
		m.watch(ctx)
	}()
	for ctx.Err() == nil {
		m.poll(ctx, out)
	}
	if n.tracker != nil {
		n.tracker.End()
	}
	<-watched
	m.leave()
	return nil
}

type partitionID struct {
	topic  string
	number int32
}

// member is the node's place in its group.
type member struct {
	node   *In
	rt     *registry.NodeRuntime
	client *kgo.Client
	link   *link
	free   chan struct{} // full when maxOpen messages are under way

	mu         sync.Mutex
	partitions map[partitionID]*partition
	joined     bool
	count      int // partitions it has
	stopping   bool
	offline    error // the brokers cannot be reached or a topic is missing
	problem    error // what the group or the topics say
	told       registry.Status
	reported   string // the last error, not to say it again and again
}

// partition knows the messages under way, the oldest first. The brokers store
// one number for a partition, below which everything is done.
type partition struct {
	open []*delivery
	gone bool
	none chan struct{} // closed when open is empty; may be nil
}

// delivery is a message under way; it is the base.Receipt of it.
type delivery struct {
	m    *member
	p    *partition
	at   kgo.Record // its place, without the content
	done bool
}

// poll takes the next records and passes them on.
func (m *member) poll(ctx context.Context, out registry.Output) {
	fetches := m.client.PollRecords(ctx, pollSize)
	// The partitions do not change hands before AllowRebalance, so each
	// record finds the partition it was fetched for.
	records := fetches.Records()
	from := make([]*partition, len(records))
	m.mu.Lock()
	for i, r := range records {
		id := partitionID{r.Topic, r.Partition}
		if m.partitions[id] == nil {
			m.partitions[id] = &partition{}
		}
		from[i] = m.partitions[id]
	}
	m.mu.Unlock()
	m.client.AllowRebalance()

	failed := false
	fetches.EachError(func(topic string, _ int32, err error) {
		if ctx.Err() != nil || errors.Is(err, kgo.ErrClientClosed) || errors.Is(err, context.Canceled) {
			return
		}
		failed = true
		if group, ok := errors.AsType[*kgo.ErrGroupSession](err); ok {
			err = fmt.Errorf("group %q: %w", m.node.Group, group.Err)
		} else if topic != "" {
			err = topicError(topic, err)
		}
		m.trouble(err)
	})
	for i, r := range records {
		if !m.pass(ctx, out, r, from[i]) {
			return
		}
	}
	if len(records) > 0 && !failed {
		m.trouble(nil)
	} else if failed && len(records) == 0 {
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
		}
	}
}

// pass gives a record to the flow and reports whether to go on.
func (m *member) pass(ctx context.Context, out registry.Output, r *kgo.Record, p *partition) bool {
	select {
	case m.free <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	d := &delivery{m: m, p: p, at: kgo.Record{Topic: r.Topic, Partition: r.Partition, Offset: r.Offset, LeaderEpoch: r.LeaderEpoch}}
	m.mu.Lock()
	if p.gone { // another member has it
		m.mu.Unlock()
		<-m.free
		return true
	}
	p.open = append(p.open, d)
	m.mu.Unlock()

	msg, err := m.node.message(r)
	switch {
	case err != nil:
		m.rt.Error(fmt.Errorf("kafka in: message %d of %s/%d: %w", r.Offset, r.Topic, r.Partition, err), msg)
		d.Ack()
	case m.node.tracker != nil:
		m.node.tracker.Send(ctx, msg, d)
	case registry.SendWait(ctx, out, 0, msg) != nil && ctx.Err() != nil:
		d.Return()
	default:
		d.Ack()
	}
	return ctx.Err() == nil
}

// Ack implements base.Receipt.
func (d *delivery) Ack() {
	m, p := d.m, d.p
	m.mu.Lock()
	d.done = true
	var last *delivery
	for len(p.open) > 0 && p.open[0].done {
		last, p.open[0] = p.open[0], nil
		p.open = p.open[1:]
	}
	if len(p.open) == 0 {
		p.open = nil
		if p.none != nil {
			close(p.none)
			p.none = nil
		}
	}
	gone := p.gone
	m.mu.Unlock()
	if last != nil && !gone {
		m.client.MarkCommitRecords(&last.at)
	}
	<-m.free
}

// Return implements base.Receipt: the message comes again, because its place
// and those behind it are not marked.
func (d *delivery) Return() bool {
	<-d.m.free
	return true
}

// message makes a message of a record. On an error it has the payload as it
// came.
func (n *In) message(r *kgo.Record) (registry.Msg, error) {
	msg := registry.Msg{"topic": r.Topic, "partition": float64(r.Partition), "offset": float64(r.Offset), "timestamp": float64(r.Timestamp.UnixMilli()), "payload": nil}
	if r.Key != nil {
		msg["key"] = base.TextOrBuffer(r.Key)
	}
	if len(r.Headers) > 0 {
		headers := map[string]any{}
		for _, h := range r.Headers {
			var value any
			if h.Value != nil {
				value = base.TextOrBuffer(h.Value)
			}
			before, again := headers[h.Key]
			list, several := before.([]any)
			switch {
			case !again:
				headers[h.Key] = value
			case several:
				headers[h.Key] = append(list, value)
			default:
				headers[h.Key] = []any{before, value}
			}
		}
		msg["headers"] = headers
		if trace, ok := headers[traceHeader].(string); ok {
			registry.NoteRemoteTrace(msg, trace)
		}
	}
	if r.Value == nil {
		return msg, nil
	}
	payload, err := base.DecodeData(r.Value, n.Datatype)
	if err != nil {
		payload = base.TextOrBuffer(r.Value)
	}
	msg["payload"] = payload
	return msg, err
}

func (m *member) assigned(_ context.Context, _ *kgo.Client, added map[string][]int32) {
	m.mu.Lock()
	m.joined = true
	for _, numbers := range added {
		m.count += len(numbers)
	}
	m.mu.Unlock()
	m.trouble(nil)
}

// revoked gives partitions to other members. The messages under way get a
// moment, so that the other member does not begin with them again.
func (m *member) revoked(ctx context.Context, _ *kgo.Client, lost map[string][]int32) {
	ctx, cancel := context.WithTimeout(ctx, handOver)
	defer cancel()
	m.mu.Lock()
	var waits []chan struct{}
	if !m.stopping {
		for topic, numbers := range lost {
			for _, number := range numbers {
				p := m.partitions[partitionID{topic, number}]
				if p == nil || len(p.open) == 0 {
					continue
				}
				if p.none == nil {
					p.none = make(chan struct{})
				}
				waits = append(waits, p.none)
			}
		}
	}
	stopping := m.stopping
	m.mu.Unlock()
	for _, none := range waits {
		select {
		case <-none:
		case <-ctx.Done():
		}
	}
	if !stopping && len(lost) > 0 {
		commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), handOver)
		defer cancel()
		_ = m.client.CommitMarkedOffsets(commit) // m.committed has the error
	}
	m.drop(lost)
}

// lost hears that the group went on without this member; it joins again.
func (m *member) lost(_ context.Context, _ *kgo.Client, lost map[string][]int32) {
	m.mu.Lock()
	m.joined = false
	m.mu.Unlock()
	m.drop(lost)
}

func (m *member) drop(lost map[string][]int32) {
	m.mu.Lock()
	for topic, numbers := range lost {
		m.count -= len(numbers)
		for _, number := range numbers {
			id := partitionID{topic, number}
			if p := m.partitions[id]; p != nil {
				p.gone = true
				delete(m.partitions, id)
			}
		}
	}
	m.count = max(m.count, 0)
	m.mu.Unlock()
	m.show()
}

// committed hears whether the brokers stored what is done.
func (m *member) committed(_ *kgo.Client, _ *kmsg.OffsetCommitRequest, resp *kmsg.OffsetCommitResponse, err error) {
	if err == nil && resp != nil {
		for _, t := range resp.Topics {
			for _, p := range t.Partitions {
				if err == nil {
					err = kerr.ErrorForCode(p.ErrorCode)
				}
			}
		}
	}
	m.mu.Lock()
	stopping := m.stopping
	m.mu.Unlock()
	// The group is sorting itself out: the messages may come again.
	if err == nil || stopping || kerr.IsRetriable(err) || errors.Is(err, context.Canceled) || errors.Is(err, kgo.ErrClientClosed) ||
		errors.Is(err, kerr.RebalanceInProgress) || errors.Is(err, kerr.IllegalGeneration) || errors.Is(err, kerr.UnknownMemberID) {
		return
	}
	m.trouble(fmt.Errorf("the brokers do not store what is done: %w", err))
}

// watch looks after the connection, of whose loss the client says nothing.
func (m *member) watch(ctx context.Context) {
	m.show()
	for {
		err := check(ctx, m.client, m.link, m.node.Topics)
		if ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		m.offline = err
		m.mu.Unlock()
		m.report(err)
		m.show()
		pause := checkEvery
		if err != nil {
			pause = checkAgain
		}
		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return
		}
	}
}

// trouble notes what the group or a topic says; nil ends it.
func (m *member) trouble(err error) {
	m.mu.Lock()
	changed := (m.problem == nil) != (err == nil)
	m.problem = err
	m.mu.Unlock()
	if err != nil || changed {
		m.report(err)
	}
	m.show()
}

// report tells catch nodes of an error once until it is over.
func (m *member) report(err error) {
	m.mu.Lock()
	text := ""
	switch {
	case err != nil:
		text = err.Error()
	case m.offline != nil:
		text = m.offline.Error()
	case m.problem != nil:
		text = m.problem.Error()
	}
	news := text != m.reported
	m.reported = text
	m.mu.Unlock()
	if err != nil && news {
		m.rt.Error(fmt.Errorf("kafka in: %w", err), nil)
	}
}

func (m *member) show() {
	m.mu.Lock()
	s := registry.Status{Fill: "yellow", Shape: "dot", Text: "connecting"}
	switch {
	case m.stopping:
		m.mu.Unlock()
		return
	case errors.Is(m.offline, kerr.UnknownTopicOrPartition):
		s = registry.Status{Fill: "red", Shape: "ring", Text: "topic missing"}
	case m.offline != nil:
		s = registry.Status{Fill: "red", Shape: "ring", Text: "not connected"}
	case m.problem != nil:
		s = registry.Status{Fill: "red", Shape: "ring", Text: "error, see the message"}
	case m.joined && m.count == 0:
		s = registry.Status{Fill: "green", Shape: "ring", Text: "ready, others have the partitions"}
	case m.joined && m.count == 1:
		s = registry.Status{Fill: "green", Shape: "dot", Text: "connected, 1 partition"}
	case m.joined:
		s = registry.Status{Fill: "green", Shape: "dot", Text: fmt.Sprintf("connected, %d partitions", m.count)}
	}
	news := s != m.told
	m.told = s
	m.mu.Unlock()
	if news {
		m.rt.Status(s)
	}
}

// leave tells the brokers what is done and that others can take over at once.
func (m *member) leave() {
	m.mu.Lock()
	m.stopping = true
	wait := leaveWait
	if m.offline != nil {
		wait = leaveWaitOffline
	}
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	if err := m.client.CommitMarkedOffsets(ctx); err != nil && len(m.client.MarkedOffsets()) > 0 {
		m.rt.Warn(fmt.Sprintf("kafka in: the brokers may not have stored what is done, messages can come again: %v", err))
	}
	_ = m.client.LeaveGroupContext(ctx)
	m.client.CloseAllowingRebalance()
}
