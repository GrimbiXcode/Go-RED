package main

import (
	"fmt"
	"maps"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/instance"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/health"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/queuenode"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/packs"
)

// handleVersion answers GET /api/version.
func (s *server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"version":   version,
		"goVersion": runtime.Version(),
		"os":        runtime.GOOS,
		"arch":      runtime.GOARCH,
		"variant":   packs.Variant(),
		"packs":     packs.Included(),
	})
}

// readiness is the answer of GET /api/ready. FailedFlows and Health are only
// for those who may read the flows.
type readiness struct {
	Status string `json:"status"` // "ready" or "not ready"
	// FailedFlows are the IDs of flows that should run but could not start.
	FailedFlows []string       `json:"failedFlows,omitempty"`
	Health      []healthReport `json:"health,omitempty"`
}

type healthReport struct {
	Flow     string         `json:"flow"`
	Node     string         `json:"node"`
	Name     string         `json:"name,omitempty"`
	Healthy  bool           `json:"healthy"`
	Critical bool           `json:"critical"`
	Faults   []health.Fault `json:"faults,omitempty"`
}

// ready says whether this server does its work: every flow that should run
// does, and no critical health node has a fault.
func (s *server) ready(reports []health.Report) bool {
	if s.engine.FlowCounts()[engine.FlowStatusError] > 0 {
		return false
	}
	return !slices.ContainsFunc(reports, func(r health.Report) bool { return r.Critical && len(r.Faults) > 0 })
}

// handleReady answers GET /api/ready, 200 or 503. Anyone may ask, since
// probes have no login.
func (s *server) handleReady(w http.ResponseWriter, r *http.Request) {
	reports := health.Reports()
	answer, status := readiness{Status: "ready"}, http.StatusOK
	if !s.ready(reports) {
		answer.Status, status = "not ready", http.StatusServiceUnavailable
	}
	if s.auth.mayRead(r) {
		for _, flow := range s.engine.GetAllFlows() {
			if flow.Status == engine.FlowStatusError {
				answer.FailedFlows = append(answer.FailedFlows, flow.ID)
			}
		}
		for _, h := range reports {
			answer.Health = append(answer.Health, healthReport{Flow: h.FlowID, Node: h.NodeID, Name: h.Name, Healthy: len(h.Faults) == 0, Critical: h.Critical, Faults: h.Faults})
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, answer)
}

// handleMetrics answers GET /metrics in the Prometheus text exposition
// format, written by hand so the server needs no client library for a
// handful of series.
func (s *server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	var b strings.Builder
	header := func(name, help, kind string) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind)
	}

	header("gored_build_info", "Build information of the running server.", "gauge")
	fmt.Fprintf(&b, "gored_build_info{version=%s,go=%s,variant=%s} 1\n", quoteLabel(version), quoteLabel(runtime.Version()), quoteLabel(packs.Variant()))

	if here := instance.Current(); here.ID != "" {
		header("gored_instance_info", "Which server this is, with the labels its operator gave it.", "gauge")
		fmt.Fprintf(&b, "gored_instance_info{id=%s,name=%s", quoteLabel(here.ID), quoteLabel(here.Name))
		for _, key := range slices.Sorted(maps.Keys(here.Labels)) {
			fmt.Fprintf(&b, ",%s=%s", key, quoteLabel(here.Labels[key]))
		}
		b.WriteString("} 1\n")
	}

	if s.agent != nil && s.agent.Link().URL != "" {
		header("gored_hub_connected", "Whether this server is connected to its hub.", "gauge")
		connected := 0
		if s.agent.Link().Connected {
			connected = 1
		}
		fmt.Fprintf(&b, "gored_hub_connected %d\n", connected)
	}
	if s.fleet != nil {
		if servers := s.fleet.Servers(); len(servers) > 0 {
			header("gored_fleet_server_online", "Whether a server of the fleet is connected to this one.", "gauge")
			for _, x := range servers {
				online := 0
				if x.Online {
					online = 1
				}
				fmt.Fprintf(&b, "gored_fleet_server_online{id=%s,name=%s} %d\n", quoteLabel(x.ID), quoteLabel(x.Name), online)
			}
		}
	}

	if s.standbys != nil {
		if groups := s.standbys.List(); len(groups) > 0 {
			header("gored_standby_active", "Which server of a standby group runs the flows; 0 for all of them if none does.", "gauge")
			for _, g := range groups {
				for _, id := range g.Members {
					active := 0
					if g.Holder == id && !g.Lost {
						active = 1
					}
					fmt.Fprintf(&b, "gored_standby_active{group=%s,server=%s} %d\n", quoteLabel(g.Name), quoteLabel(id), active)
				}
			}
		}
	}

	header("gored_uptime_seconds", "Seconds since the server started.", "gauge")
	fmt.Fprintf(&b, "gored_uptime_seconds %d\n", int(time.Since(s.startedAt).Seconds()))

	header("gored_flows", "Known flows by status.", "gauge")
	counts := s.engine.FlowCounts()
	for _, status := range []engine.FlowStatus{engine.FlowStatusActive, engine.FlowStatusInactive, engine.FlowStatusError} {
		fmt.Fprintf(&b, "gored_flows{status=%s} %d\n", quoteLabel(statusLabel(status)), counts[status])
	}

	bit := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	reports := health.Reports()
	header("gored_ready", "What /api/ready answers: 1 if every flow that should run does and no critical health node has a fault.", "gauge")
	fmt.Fprintf(&b, "gored_ready %d\n", bit(s.ready(reports)))
	header("gored_active", "What /api/active answers: 0 on the reserve of a standby group, where no flows run.", "gauge")
	fmt.Fprintf(&b, "gored_active %d\n", bit(s.active()))
	header("gored_health_status", "What every running health node says, 1 or 0 with a fault.", "gauge")
	for _, h := range reports {
		fmt.Fprintf(&b, "gored_health_status{flow=%s,node=%s,name=%s,critical=%s} %d\n", quoteLabel(h.FlowID), quoteLabel(h.NodeID), quoteLabel(h.Name), quoteLabel(strconv.FormatBool(h.Critical)), bit(len(h.Faults) == 0))
	}

	stats := s.engine.NodeStats()
	header("gored_node_messages_total", "Messages handled per node of every running flow since its deploy.", "counter")
	for _, st := range stats {
		fmt.Fprintf(&b, "gored_node_messages_total{flow=%s,node=%s,type=%s} %d\n", quoteLabel(st.FlowID), quoteLabel(st.NodeID), quoteLabel(st.NodeType), st.Messages)
	}
	header("gored_node_errors_total", "Failed node executions per node of every running flow since its deploy.", "counter")
	for _, st := range stats {
		fmt.Fprintf(&b, "gored_node_errors_total{flow=%s,node=%s,type=%s} %d\n", quoteLabel(st.FlowID), quoteLabel(st.NodeID), quoteLabel(st.NodeType), st.Errors)
	}

	header("gored_node_dropped_total", "Messages lost per node of every running flow since its deploy.", "counter")
	for _, st := range stats {
		fmt.Fprintf(&b, "gored_node_dropped_total{flow=%s,node=%s,type=%s} %d\n", quoteLabel(st.FlowID), quoteLabel(st.NodeID), quoteLabel(st.NodeType), st.Dropped)
	}
	header("gored_node_duration_seconds", "How long a node took for a message, waiting included, per node of every running flow since its deploy.", "histogram")
	for _, st := range stats {
		labels := fmt.Sprintf("flow=%s,node=%s,type=%s", quoteLabel(st.FlowID), quoteLabel(st.NodeID), quoteLabel(st.NodeType))
		var total uint64
		for _, n := range st.Runtime.Counts {
			total += n
		}
		if total == 0 {
			continue // every node is many series; most config nodes never have a message
		}
		var upTo uint64
		for i, bound := range engine.RuntimeBounds {
			upTo += st.Runtime.Counts[i]
			fmt.Fprintf(&b, "gored_node_duration_seconds_bucket{%s,le=\"%g\"} %d\n", labels, bound.Seconds(), upTo)
		}
		fmt.Fprintf(&b, "gored_node_duration_seconds_bucket{%s,le=\"+Inf\"} %d\n", labels, total)
		fmt.Fprintf(&b, "gored_node_duration_seconds_sum{%s} %g\n", labels, st.Runtime.Sum.Seconds())
		fmt.Fprintf(&b, "gored_node_duration_seconds_count{%s} %d\n", labels, total)
	}

	header("gored_flow_queued_messages", "Messages waiting in every running flow.", "gauge")
	queued := s.engine.QueuedMessages()
	for _, id := range slices.Sorted(maps.Keys(queued)) {
		fmt.Fprintf(&b, "gored_flow_queued_messages{flow=%s} %d\n", quoteLabel(id), queued[id])
	}

	header("gored_messages_dropped_total", "Messages lost since the server started, because a flow was full or stopped.", "counter")
	fmt.Fprintf(&b, "gored_messages_dropped_total %d\n", s.engine.MessagesDropped())
	header("gored_events_dropped_total", "Runtime events dropped because the event queue was full.", "counter")
	fmt.Fprintf(&b, "gored_events_dropped_total %d\n", s.engine.EventsDropped())

	if s.tracer != nil {
		sent, dropped := s.tracer.Counts()
		header("gored_trace_spans_total", "Steps of traces the collector took (sent) or that were given up (dropped).", "counter")
		fmt.Fprintf(&b, "gored_trace_spans_total{result=\"sent\"} %d\ngored_trace_spans_total{result=\"dropped\"} %d\n", sent, dropped)
	}

	backlogs := queuenode.Backlogs()
	header("gored_queue_messages", "Messages on disk per running queue node.", "gauge")
	for _, q := range backlogs {
		fmt.Fprintf(&b, "gored_queue_messages{flow=%s,node=%s} %d\n", quoteLabel(q.FlowID), quoteLabel(q.NodeID), q.Messages)
	}
	header("gored_queue_bytes", "Size of these messages.", "gauge")
	for _, q := range backlogs {
		fmt.Fprintf(&b, "gored_queue_bytes{flow=%s,node=%s} %d\n", quoteLabel(q.FlowID), quoteLabel(q.NodeID), q.Bytes)
	}
	header("gored_queue_oldest_timestamp_seconds", "When the oldest of these messages came, since unix epoch in seconds.", "gauge")
	for _, q := range backlogs {
		if !q.Oldest.IsZero() {
			fmt.Fprintf(&b, "gored_queue_oldest_timestamp_seconds{flow=%s,node=%s} %d\n", quoteLabel(q.FlowID), quoteLabel(q.NodeID), q.Oldest.Unix())
		}
	}

	failed := s.engine.FailedCounts()
	header("gored_failed_messages", "Failed messages that wait for somebody, per flow that keeps them.", "gauge")
	for _, id := range slices.Sorted(maps.Keys(failed)) {
		fmt.Fprintf(&b, "gored_failed_messages{flow=%s} %d\n", quoteLabel(id), failed[id])
	}

	header("gored_http_requests_refused_total", "Requests refused before they reached a flow, per endpoint and reason.", "counter")
	for _, r := range httpserver.RefusedRequests() {
		fmt.Fprintf(&b, "gored_http_requests_refused_total{flow=%s,node=%s,type=%s,reason=%s} %d\n", quoteLabel(r.FlowID), quoteLabel(r.NodeID), quoteLabel(r.NodeType), quoteLabel(string(r.Reason)), r.Count)
	}

	header("gored_certificate_expiry_timestamp_seconds", "When the certificates of running tls-config nodes and of the server (kind server) end, since unix epoch in seconds.", "gauge")
	for _, c := range tlsconfig.Expiries() {
		fmt.Fprintf(&b, "gored_certificate_expiry_timestamp_seconds{flow=%s,node=%s,kind=%s} %d\n", quoteLabel(c.FlowID), quoteLabel(c.NodeID), quoteLabel(c.Kind), c.Ends.Unix())
	}

	if counter, ok := s.notify.(interface{ ClientCount() int }); ok {
		header("gored_websocket_clients", "Connected editor WebSocket clients.", "gauge")
		fmt.Fprintf(&b, "gored_websocket_clients %d\n", counter.ClientCount())
	}

	header("go_goroutines", "Number of goroutines.", "gauge")
	fmt.Fprintf(&b, "go_goroutines %d\n", runtime.NumGoroutine())
	header("process_start_time_seconds", "Start time of the process since unix epoch in seconds.", "gauge")
	fmt.Fprintf(&b, "process_start_time_seconds %d\n", s.startedAt.Unix())

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}

// statusLabel maps the engine's flow status to the editor's vocabulary.
func statusLabel(status engine.FlowStatus) string {
	switch status {
	case engine.FlowStatusActive:
		return "running"
	case engine.FlowStatusInactive:
		return "draft"
	default:
		return string(status)
	}
}

// quoteLabel escapes a label value for the exposition format.
func quoteLabel(v string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return `"` + replacer.Replace(v) + `"`
}
