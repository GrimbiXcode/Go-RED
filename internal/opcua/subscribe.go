package opcua

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/gopcua/opcua"
	"github.com/gopcua/opcua/ua"
)

const (
	keepAliveEvery = 10 * time.Second
	// lifetime is how long the server keeps a subscription nobody asks for.
	lifetime = 2 * time.Minute
	// silence is when a subscription counts as dead. The clock of the server
	// is watched along with it, so there is always something to hear.
	silence = 45 * time.Second
	// retryItems is when values are asked for again that the server did not
	// know, in case its program has changed.
	retryItems = 30 * time.Second
	drainTime  = 5 * time.Second
	clockItem  = math.MaxUint32
)

// Watched is a value to subscribe to. Name is what errors call it.
type Watched struct {
	Name    string
	Address Address
}

// Subscription says how to watch values.
type Subscription struct {
	Values []Watched
	// Publish is how often the server sends what has changed, Sample how
	// often it looks; 0: as often as it sends.
	Publish, Sample time.Duration
	// Queue is how many changes of a value the server keeps in between.
	Queue int
	// Deadband is how far a number has to move to count.
	Deadband float64
}

// Change is a new value.
type Change struct {
	Index int // in Subscription.Values
	Value
	// Dropped means that there were more changes than the queue holds.
	Dropped bool
}

// Subscribe reports every change of the values until ctx ends. The values at
// the beginning count as changes, also after the connection was lost and the
// server has forgotten the subscription. onState is told what is wrong, with
// nil once nothing is. Both are called one after the other and must not block.
func (c *Client) Subscribe(ctx context.Context, sub Subscription, onChange func(Change), onState func(error)) {
	for ctx.Err() == nil {
		s, err := c.connected(ctx)
		_, _, changed := c.current()
		if err == nil {
			err = c.watchOn(ctx, s, sub, onChange, onState)
		} else if ctx.Err() == nil {
			onState(err)
			select {
			case <-changed:
			case <-time.After(longestPause): // between connected and current
			case <-ctx.Done():
			}
			continue
		}
		if ctx.Err() != nil {
			return
		}
		onState(err)
		select {
		case <-time.After(firstPause):
		case <-ctx.Done():
		}
	}
}

// watching is a subscription on one session.
type watching struct {
	Subscription
	s    *session
	sub  *opcua.Subscription
	last map[int]float64 // of values whose deadband the server does not know
}

func (c *Client) watchOn(ctx context.Context, s *session, set Subscription, onChange func(Change), onState func(error)) error {
	count := func(d time.Duration) uint32 { return uint32(max(1, (d+set.Publish-1)/set.Publish)) }
	notes := make(chan *opcua.PublishNotificationData, 16)
	sub, err := s.Client.Subscribe(ctx, &opcua.SubscriptionParameters{
		Interval: set.Publish, MaxKeepAliveCount: count(keepAliveEvery), LifetimeCount: max(count(lifetime), 3*count(keepAliveEvery)),
	}, notes)
	if err != nil {
		return tidy(err)
	}
	w := &watching{Subscription: set, s: s, sub: sub, last: map[int]float64{}}
	defer w.end(notes)

	missing, problem, err := w.add(ctx, everything(len(set.Values)))
	if err != nil {
		return tidy(err)
	}
	hasClock := w.addClock(ctx)
	onState(problem)

	retry := time.NewTicker(retryItems)
	defer retry.Stop()
	limit := max(silence, 4*sub.RevisedPublishingInterval)
	quiet := time.NewTimer(limit)
	defer quiet.Stop()
	broken := false
	_, _, changed := c.current()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.gone:
			return ErrNotConnected
		case <-changed:
			var err error
			_, err, changed = c.current()
			switch {
			case err != nil && !broken:
				onState(err)
			case err == nil && broken:
				onState(problem)
				quiet.Reset(limit)
			}
			broken = err != nil
		case <-quiet.C:
			if hasClock && !broken {
				return errors.New("the server has stopped sending values")
			}
		case <-retry.C:
			if len(missing) == 0 || broken {
				continue
			}
			before := problem
			if missing, problem, err = w.add(ctx, missing); err != nil {
				return tidy(err)
			}
			if fmt.Sprint(before) != fmt.Sprint(problem) {
				onState(problem)
			}
		case note := <-notes:
			quiet.Reset(limit)
			switch x := note.Value.(type) {
			case *ua.DataChangeNotification:
				w.pass(x, onChange)
			case *ua.StatusChangeNotification:
				if code := Status(x.Status); !code.Good() {
					return fmt.Errorf("the server has ended the subscription: %w", code)
				}
			}
			if note.Error != nil {
				return tidy(note.Error)
			}
		}
	}
}

func everything(n int) []int {
	all := make([]int, n)
	for i := range all {
		all[i] = i
	}
	return all
}

// end takes the subscription back. The library waits for somebody to take
// what it has received, and other subscriptions wait with it.
func (w *watching) end(notes <-chan *opcua.PublishNotificationData) {
	go func() {
		stop := time.After(drainTime)
		for {
			select {
			case <-notes:
			case <-stop:
				return
			}
		}
	}()
	select {
	case <-w.s.gone: // and the subscription with it
	default:
		ctx, cancel := context.WithTimeout(context.Background(), closeTime)
		defer cancel()
		_ = w.sub.Cancel(ctx)
	}
}

// add asks the server to watch the values at these indexes. It returns those
// it does not take, and an error that names them.
func (w *watching) add(ctx context.Context, indexes []int) (missing []int, problem, err error) {
	filtered := w.Deadband > 0
	var problems []string
	refuse := func(i int, reason error) {
		missing = append(missing, i)
		problems = append(problems, w.Values[i].Name+": "+reason.Error())
	}
	var ids []*ua.NodeID
	var at []int
	for _, i := range indexes {
		id, err := w.Values[i].Address.resolve(w.s.Namespaces())
		if err != nil {
			refuse(i, err)
			continue
		}
		ids, at = append(ids, id), append(at, i)
	}
	for {
		var againIDs []*ua.NodeID
		var again []int
		err := each(len(ids), w.s.limits.monitor, func(from, to int) error {
			items := make([]*ua.MonitoredItemCreateRequest, 0, to-from)
			for j := from; j < to; j++ {
				items = append(items, w.item(ids[j], uint32(at[j]), filtered))
			}
			res, err := w.sub.Monitor(ctx, ua.TimestampsToReturnBoth, items...)
			if err != nil {
				return err
			}
			for j, r := range res.Results {
				i := at[from+j]
				switch {
				case Status(r.StatusCode).Good():
				case filtered && noFilter[r.StatusCode]:
					againIDs, again = append(againIDs, ids[from+j]), append(again, i)
					w.last[i] = math.NaN()
				default:
					refuse(i, Status(r.StatusCode))
				}
			}
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
		if len(again) == 0 {
			break
		}
		ids, at, filtered = againIDs, again, false
	}
	if len(problems) > 0 {
		problem = errors.New(strings.Join(problems, "; "))
	}
	return missing, problem, nil
}

// noFilter are the answers of a server that knows no deadband, at least not
// for a value like this.
var noFilter = map[ua.StatusCode]bool{
	ua.StatusBadFilterNotAllowed: true, ua.StatusBadMonitoredItemFilterUnsupported: true, ua.StatusBadMonitoredItemFilterInvalid: true,
	ua.StatusBadDeadbandFilterInvalid: true,
}

func (w *watching) item(id *ua.NodeID, handle uint32, filtered bool) *ua.MonitoredItemCreateRequest {
	item := opcua.NewMonitoredItemCreateRequestWithDefaults(id, ua.AttributeIDValue, handle)
	sample := w.Sample
	if sample <= 0 {
		sample = w.Publish
	}
	item.RequestedParameters.SamplingInterval = float64(sample) / float64(time.Millisecond)
	item.RequestedParameters.QueueSize = uint32(max(1, w.Queue))
	if filtered {
		item.RequestedParameters.Filter = ua.NewExtensionObject(&ua.DataChangeFilter{
			Trigger: ua.DataChangeTriggerStatusValue, DeadbandType: uint32(ua.DeadbandTypeAbsolute), DeadbandValue: w.Deadband,
		})
	}
	return item
}

// addClock watches the clock of the server. It reports whether there is one.
func (w *watching) addClock(ctx context.Context) bool {
	item := opcua.NewMonitoredItemCreateRequestWithDefaults(nodeCurrentTime, ua.AttributeIDValue, clockItem)
	item.RequestedParameters.SamplingInterval = float64(keepAliveEvery / time.Millisecond)
	item.RequestedParameters.QueueSize = 1
	res, err := w.sub.Monitor(ctx, ua.TimestampsToReturnNeither, item)
	return err == nil && len(res.Results) == 1 && Status(res.Results[0].StatusCode).Good()
}

func (w *watching) pass(note *ua.DataChangeNotification, onChange func(Change)) {
	for _, item := range note.MonitoredItems {
		if item == nil || int64(item.ClientHandle) >= int64(len(w.Values)) {
			continue // the clock
		}
		i := int(item.ClientHandle)
		value := valueOf(item.Value, w.s.Namespaces())
		if last, ok := w.last[i]; ok {
			if f, isNumber := value.Value.(float64); isNumber {
				if math.Abs(f-last) <= w.Deadband {
					continue
				}
				w.last[i] = f
			} else {
				w.last[i] = math.NaN() // whatever comes next is news
			}
		}
		onChange(Change{Index: i, Value: value, Dropped: value.Status.overflow()})
	}
}
