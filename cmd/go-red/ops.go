package main

import (
	"fmt"
	"maps"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/queuenode"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
)

// handleVersion answers GET /api/version.
func (s *server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"version":   version,
		"goVersion": runtime.Version(),
		"os":        runtime.GOOS,
		"arch":      runtime.GOARCH,
	})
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
	fmt.Fprintf(&b, "gored_build_info{version=%s,go=%s} 1\n", quoteLabel(version), quoteLabel(runtime.Version()))

	header("gored_uptime_seconds", "Seconds since the server started.", "gauge")
	fmt.Fprintf(&b, "gored_uptime_seconds %d\n", int(time.Since(s.startedAt).Seconds()))

	header("gored_flows", "Known flows by status.", "gauge")
	counts := s.engine.FlowCounts()
	for _, status := range []engine.FlowStatus{engine.FlowStatusActive, engine.FlowStatusInactive, engine.FlowStatusError} {
		fmt.Fprintf(&b, "gored_flows{status=%s} %d\n", quoteLabel(statusLabel(status)), counts[status])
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
	header("gored_flow_queued_messages", "Messages waiting in every running flow.", "gauge")
	queued := s.engine.QueuedMessages()
	for _, id := range slices.Sorted(maps.Keys(queued)) {
		fmt.Fprintf(&b, "gored_flow_queued_messages{flow=%s} %d\n", quoteLabel(id), queued[id])
	}

	header("gored_messages_dropped_total", "Messages lost since the server started, because a flow was full or stopped.", "counter")
	fmt.Fprintf(&b, "gored_messages_dropped_total %d\n", s.engine.MessagesDropped())
	header("gored_events_dropped_total", "Runtime events dropped because the event queue was full.", "counter")
	fmt.Fprintf(&b, "gored_events_dropped_total %d\n", s.engine.EventsDropped())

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

	header("gored_http_requests_refused_total", "Requests refused before they reached a flow, per endpoint and reason.", "counter")
	for _, r := range httpserver.RefusedRequests() {
		fmt.Fprintf(&b, "gored_http_requests_refused_total{flow=%s,node=%s,type=%s,reason=%s} %d\n", quoteLabel(r.FlowID), quoteLabel(r.NodeID), quoteLabel(r.NodeType), quoteLabel(string(r.Reason)), r.Count)
	}

	header("gored_certificate_expiry_timestamp_seconds", "When the certificates of running tls-config nodes end, since unix epoch in seconds.", "gauge")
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
