// Package fleetstatus provides the node that tells when a server of the
// fleet is away, has a fault or an old version.
package fleetstatus

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/fleet"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The outputs.
const (
	outProblem = iota
	outSolved
	outOverview
)

// The reasons, msg.fleet.reason.
const (
	reasonOffline  = "offline"
	reasonFault    = "fault"
	reasonOutdated = "outdated"
)

const stateKey = "problems"

// lookEvery is how often the node looks. The servers report every 5 s.
// A test shortens it.
var lookEvery = 5 * time.Second

// Source is the hub this server is.
type Source struct {
	Servers func() []fleet.Server
	// Version is that of this server.
	Version string
}

var source atomic.Pointer[Source]

// SetSource says where the nodes of this process find the fleet.
func SetSource(s Source) { source.Store(&s) }

// problem is something that was reported, kept in the node's context.
type problem struct {
	Server string    `json:"server"` // ID
	Name   string    `json:"name"`
	Topic  string    `json:"topic"`
	Reason string    `json:"reason"`
	Text   string    `json:"text"`
	Since  time.Time `json:"since"`
}

// Node looks at the servers that report to this one.
type Node struct {
	// Servers are the words that a server must have in its name or labels.
	Servers string
	// Offline is how long a server may be away.
	Offline  time.Duration
	ShutDown bool
	Faults   bool
	Outdated bool
	// Version is the oldest that is not outdated; empty means this server's.
	Version string
	Store   string

	mu       sync.Mutex
	rt       *registry.NodeRuntime
	started  time.Time
	problems map[string]problem
	now      func() time.Time
}

// Open implements registry.Opener: it goes on with what was reported before.
func (n *Node) Open(rt *registry.NodeRuntime) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rt, n.started, n.problems = rt, n.now(), nil
	base.LoadState(n.store(), stateKey, &n.problems)
	if n.problems == nil {
		n.problems = map[string]problem{}
	}
	return nil
}

func (n *Node) store() registry.ContextStore {
	return n.rt.Context(registry.ContextScopeNode, n.Store)
}

type outgoing struct {
	port int
	msg  registry.Msg
}

// Start implements registry.Starter.
func (n *Node) Start(ctx context.Context, out registry.Output) error {
	ticker := time.NewTicker(lookEvery)
	defer ticker.Stop()
	for {
		send, _ := n.look()
		for _, m := range send {
			_ = registry.SendWait(ctx, out, m.port, m.msg) // a loss is counted, otherwise the flow stops
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Receive implements registry.InputNode: any message asks for the overview.
func (n *Node) Receive(_ context.Context, msg registry.Msg, out registry.Output) error {
	send, servers := n.look()
	for _, m := range send {
		out.Send(m.port, m.msg)
	}
	list, online := make([]any, len(servers)), 0
	for i, s := range servers {
		list[i] = overview(s)
		if s.Online {
			online++
		}
	}
	msg["payload"] = list
	msg["fleet"] = map[string]any{"servers": len(servers), "online": online, "offline": len(servers) - online}
	out.Send(outOverview, msg)
	return nil
}

// look compares what is with what was reported.
func (n *Node) look() (send []outgoing, servers []fleet.Server) {
	n.mu.Lock()
	defer n.mu.Unlock()
	s := source.Load()
	if s == nil {
		n.rt.Status(registry.Status{Fill: "grey", Shape: "ring", Text: "no fleet"})
		return nil, nil
	}
	all := s.Servers()
	names := map[string]int{}
	for _, x := range all {
		names[nameOf(x)]++
	}
	now := n.now()
	next, known := map[string]problem{}, map[string]fleet.Server{}
	for _, x := range all {
		if !matches(x, n.Servers) {
			continue
		}
		servers = append(servers, x)
		known[x.ID] = x
		title := nameOf(x)
		if names[title] > 1 {
			title += " (" + x.ID[:min(8, len(x.ID))] + ")"
		}
		found, silent := n.problemsOf(x, title, s.Version, now)
		for key, p := range found {
			if before, ok := n.problems[key]; ok {
				p = before
			} else {
				send = append(send, outgoing{outProblem, message(p, x, "problem", now)})
			}
			next[key] = p
		}
		if silent { // a server that says nothing has solved nothing
			for key, p := range n.problems {
				if _, ok := next[key]; !ok && p.Server == x.ID && n.wants(p.Reason) && (p.Reason != reasonOffline || !x.Online) {
					next[key] = p
				}
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(n.problems)) {
		p := n.problems[key]
		if _, ok := next[key]; ok {
			continue
		}
		event := "solved"
		x, ok := known[p.Server]
		if !ok || !n.wants(p.Reason) {
			event = "removed"
		}
		if !ok {
			x = fleet.Server{ID: p.Server, Name: p.Name}
		}
		send = append(send, outgoing{outSolved, message(p, x, event, now)})
	}
	slices.SortStableFunc(send, func(a, b outgoing) int {
		return strings.Compare(a.msg["topic"].(string), b.msg["topic"].(string))
	})
	if !reflect.DeepEqual(next, n.problems) {
		n.problems = next
		base.KeepState(n.store(), stateKey, next)
	}
	n.report(servers)
	return send, servers
}

func (n *Node) wants(reason string) bool {
	return reason == reasonOffline || reason == reasonFault && n.Faults || reason == reasonOutdated && n.Outdated
}

// problemsOf lists what is wrong with a server. silent means that it says
// nothing now, so other problems may still be there.
func (n *Node) problemsOf(x fleet.Server, title, version string, now time.Time) (found map[string]problem, silent bool) {
	found = map[string]problem{}
	add := func(reason, detail, topic, text string, since time.Time) {
		found[strings.Join([]string{x.ID, reason, detail}, "/")] = problem{Server: x.ID, Name: title, Reason: reason, Topic: topic, Text: title + ": " + text, Since: since.UTC()}
	}
	if !x.Online {
		since := x.Since
		if since.IsZero() {
			since = x.Joined
		}
		// After a start of this server the others need time to come back.
		away := now.Sub(since)
		waited := min(away, now.Sub(n.started))
		if waited >= n.Offline && (n.ShutDown || !x.Stopped) {
			text := "offline for " + base.DurationText(away)
			if x.Stopped {
				text = "shut down " + base.DurationText(away) + " ago"
			}
			add(reasonOffline, "", title+" "+reasonOffline, text, since)
		}
		return found, true
	}
	if x.Status == nil {
		return found, true
	}
	if n.Faults {
		for _, f := range x.Status.Faults {
			about := strings.TrimSpace(f.Node + " " + f.Topic)
			add(reasonFault, strings.Join([]string{f.Flow, f.Node, f.Topic}, "/"), title+" "+about, strings.TrimSuffix(about+": "+f.Text, ": "), f.Since)
		}
		for _, f := range x.Status.Flows {
			if f.Status == "error" {
				add(reasonFault, "flow/"+f.ID, title+" "+f.Name, "the flow "+f.Name+" could not start", now)
			}
		}
		if x.Twice {
			add(reasonFault, "twice", title+" identity", "two servers use the same identity", now)
		}
	}
	if n.Version != "" {
		version = n.Version
	}
	if n.Outdated && older(x.Version, version) {
		add(reasonOutdated, "", title+" version", fmt.Sprintf("has version %s, not %s", x.Version, version), now)
	}
	return found, false
}

func message(p problem, x fleet.Server, event string, now time.Time) registry.Msg {
	text := p.Text
	switch {
	case event == "problem":
	case event == "removed":
		text = p.Name + ": not watched any more"
	case p.Reason == reasonOffline:
		text = p.Name + ": online again after " + base.DurationText(now.Sub(p.Since))
	case p.Reason == reasonOutdated:
		text = p.Name + ": has version " + x.Version + " now"
	default:
		text = "Solved: " + p.Text
	}
	info := overview(x)
	maps.Copy(info, map[string]any{"event": event, "problem": event == "problem", "reason": p.Reason, "problemSince": stamp(p.Since)})
	return registry.Msg{"topic": p.Topic, "payload": text, "fleet": info}
}

// overview is what a message says about a server.
func overview(x fleet.Server) map[string]any {
	labels := map[string]any{}
	for k, v := range x.Labels {
		labels[k] = v
	}
	out := map[string]any{"id": x.ID, "name": nameOf(x), "labels": labels, "version": x.Version, "online": x.Online, "stopped": x.Stopped}
	if !x.Since.IsZero() {
		out["since"] = stamp(x.Since)
	}
	if s := x.Status; s != nil && x.Online {
		running := 0
		for _, f := range s.Flows {
			if f.Status == "running" {
				running++
			}
		}
		maps.Copy(out, map[string]any{"ready": s.Ready, "flows": len(s.Flows), "running": running, "faults": len(s.Faults), "queued": s.Queued, "failed": s.Failed})
	}
	return out
}

func nameOf(x fleet.Server) string {
	if x.Name != "" {
		return x.Name
	}
	return x.ID
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// matches reports whether every word is in the name, the ID or a label
// (key=value), like the search in the editor.
func matches(x fleet.Server, words string) bool {
	text := x.Name + "\n" + x.ID
	for k, v := range x.Labels {
		text += "\n" + k + "=" + v
	}
	text = strings.ToLower(text)
	for _, word := range strings.Fields(strings.ToLower(words)) {
		if !strings.Contains(text, word) {
			return false
		}
	}
	return true
}

func (n *Node) report(servers []fleet.Server) {
	away, bad := 0, map[string]bool{}
	for _, x := range servers {
		if !x.Online {
			away++
		}
	}
	for _, p := range n.problems {
		bad[p.Server] = true
	}
	s := registry.Status{Fill: "green", Shape: "dot", Text: fmt.Sprintf("%d servers ok", len(servers))}
	switch {
	case len(servers) == 0:
		s = registry.Status{Fill: "grey", Shape: "ring", Text: "no servers"}
	case len(bad) > 0:
		s = registry.Status{Fill: "red", Shape: "dot", Text: fmt.Sprintf("%d of %d servers with problems", len(bad), len(servers))}
	case away > 0:
		s = registry.Status{Fill: "yellow", Shape: "ring", Text: fmt.Sprintf("%d of %d servers away", away, len(servers))}
	}
	n.rt.Status(s)
}

// SetConfig implements registry.Node.
func (n *Node) SetConfig(config map[string]any) error {
	c := base.Config(config)
	n.Servers = c.String("servers", "")
	n.ShutDown = c.Bool("shutDown", true)
	n.Faults = c.Bool("faults", true)
	n.Outdated = c.Bool("outdated", true)
	n.Version = strings.TrimSpace(c.String("version", ""))
	n.Store = strings.TrimSpace(c.String("store", ""))
	if _, _, ok := parseVersion(n.Version); n.Version != "" && !ok {
		return fmt.Errorf("fleet status: %q is not a version like 2.1.0", n.Version)
	}
	seconds := c.Float("offline", 120)
	if !(seconds >= 0 && seconds <= 30*24*3600) {
		return fmt.Errorf("fleet status: the time a server may be away must be from 0 seconds to 30 days")
	}
	n.Offline = time.Duration(seconds * float64(time.Second))
	if n.now == nil {
		n.now = time.Now
	}
	return nil
}

func init() {
	err := registry.GetGlobalRegistry().RegisterFactory("fleet status", func() registry.Node { return &Node{} }, registry.NodeMetadata{
		ID:          "fleet status",
		Type:        "fleet status",
		Name:        "Fleet status",
		Description: "Tells when a server of the fleet is away, has a fault or an old version",
		Category:    "input",
		Inputs:      []registry.Port{{ID: "input", Name: "Input", Description: "Any message asks for the overview"}},
		Outputs: []registry.Port{
			{ID: "problem", Name: "Problem", Description: "A server is away, has a fault or an old version"},
			{ID: "solved", Name: "Solved", Description: "A problem that was reported is over"},
			{ID: "overview", Name: "Overview", Description: "All servers as a list, for each message that comes in"},
		},
		ConfigSchema: registry.Schema{
			Properties: map[string]registry.Property{
				"servers": {
					Type: "string", Label: "Only servers with", Order: 1, Widget: registry.WidgetText, Default: "", Placeholder: "plant=north line",
					Description: "words from the name or labels; empty: all servers",
				},
				"offline": {
					Type: "number", Label: "Report as offline after seconds", Order: 2, Widget: registry.WidgetNumber, Default: 120, Min: base.FloatPtr(0),
				},
				"shutDown": {Type: "boolean", Label: "Also those that were shut down", Order: 3, Widget: registry.WidgetBoolean, Default: true},
				"faults":   {Type: "boolean", Label: "Faults", Order: 4, Widget: registry.WidgetBoolean, Default: true, Description: "of the health nodes there, and flows that could not start"},
				"outdated": {Type: "boolean", Label: "Old versions", Order: 5, Widget: registry.WidgetBoolean, Default: true},
				"version": {
					Type: "string", Label: "Oldest version that is good", Order: 6, Widget: registry.WidgetText, Default: "", Placeholder: "that of this server",
					VisibleWhen: &registry.Condition{Property: "outdated", Values: []string{"true"}},
				},
				"store": {
					Type: "string", Label: "Context store", Order: 7, Widget: registry.WidgetText, Default: "", Placeholder: "default",
					Description: "one on disk remembers what was reported",
				},
			},
		},
		Help: `Looks at the servers that report to this one, the hub (*Fleet…* in the main menu), and tells what is wrong with them.

**Output 1** sends one message when a problem begins, **output 2** when it is over. ` + "`msg.payload`" + ` is a text, ready for a ` + "`notify`, `escalate` or `e-mail`" + ` node. ` + "`msg.topic`" + ` is the same for both messages. For an ` + "`alarm`" + ` node connect both outputs and take ` + "`msg.fleet.problem`" + ` as the value.

- **Offline**: the server is away for longer than allowed. After a restart of the hub the time starts anew, so that the others can come back.
- **Faults**: what the ` + "`health`" + ` nodes on the server report, each on its own; a flow that could not start; two servers with one identity.
- **Old version**: older than the one given here, or than this server.

While a server is away its other problems stay as they were. A server that leaves the fleet ends its problems.

**Output 3** answers any message with the list of all servers in ` + "`msg.payload`" + `, for a table or a database. ` + "`msg.fleet`" + ` has the numbers: ` + "`servers`, `online`, `offline`" + `.

In the messages of outputs 1 and 2 ` + "`msg.fleet`" + ` has ` + "`event` (`problem`, `solved`, `removed`), `problem`, `reason` (`offline`, `fault`, `outdated`), `id`, `name`, `labels`, `version`, `online`, `since`, `problemSince`" + ` and, while the server is online, ` + "`ready`, `flows`, `running`, `faults`, `queued`, `failed`" + `.`,
		Icon: "server",
		Tags: []string{"fleet", "hub", "server", "offline", "version", "monitoring"},
	})
	if err != nil {
		panic(err)
	}
}
