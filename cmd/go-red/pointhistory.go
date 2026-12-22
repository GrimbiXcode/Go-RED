package main

import (
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/points"
	"github.com/GrimbiXcode/Go-RED/internal/timeline"
)

const (
	defaultBuckets = 300
	maxBuckets     = 2000
)

// handlePointHistory answers for any point; editing a dashboard needs it for
// tiles that are not published yet.
func (s *server) handlePointHistory(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	s.writeHistory(w, r, r.PathValue("path"))
}

// handleDashboardHistory answers only for points the dashboard shows, as
// commands do, so rights can be given per dashboard.
func (s *server) handleDashboardHistory(w http.ResponseWriter, r *http.Request) {
	if !s.hasDashboards(w) {
		return
	}
	d, err := s.dashboards.Get(r.PathValue("id"))
	if err != nil {
		writeDashboardError(w, err)
		return
	}
	path := r.URL.Query().Get("point")
	if !slices.Contains(d.Points(), path) {
		writeDashboardError(w, points.ErrNotFound)
		return
	}
	s.writeHistory(w, r, path)
}

// writeHistory sends the last hours of a point.
func (s *server) writeHistory(w http.ResponseWriter, r *http.Request, path string) {
	number := func(name string, fallback, highest int) (int, bool) {
		text := r.URL.Query().Get(name)
		if text == "" {
			return fallback, true
		}
		n, err := strconv.Atoi(text)
		return n, err == nil && n >= 1 && n <= highest
	}
	hours, ok1 := number("hours", 24, timeline.MaxDays*24)
	buckets, ok2 := number("buckets", defaultBuckets, maxBuckets)
	if !ok1 || !ok2 {
		writeError(w, http.StatusBadRequest, "hours or buckets is out of range")
		return
	}
	p, ok := s.points.Get(path)
	if !ok {
		writeDashboardError(w, points.ErrNotFound)
		return
	}
	to := time.Now()
	from := to.Add(-time.Duration(hours) * time.Hour)
	out := dto.PointHistory{From: from.UnixMilli(), To: to.UnixMilli(), Times: []int64{}, Mean: []*float64{}, Min: []*float64{}, Max: []*float64{}, Spans: []dto.PointSpan{}}
	if s.history == nil || p.History == 0 {
		writeJSON(w, http.StatusOK, out)
		return
	}
	if p.Shows == points.KindBoolean {
		spans, on, err := s.history.Spans(path, from, to)
		if err != nil {
			writeDashboardError(w, err)
			return
		}
		for _, x := range spans {
			out.Spans = append(out.Spans, dto.PointSpan(x))
		}
		out.OnMs = on.Milliseconds()
	} else {
		n, err := s.history.Numbers(path, from, to, buckets, time.Duration(p.StaleAfter()*float64(time.Second)))
		if err != nil {
			writeDashboardError(w, err)
			return
		}
		out.Times = append(out.Times, n.Times...)
		out.Mean, out.Min, out.Max = nullable(n.Mean), nullable(n.Min), nullable(n.Max)
	}
	writeJSON(w, http.StatusOK, out)
}

// nullable turns NaN, which JSON does not have, into null.
func nullable(in []float64) []*float64 {
	out := make([]*float64, len(in))
	for i := range in {
		if !math.IsNaN(in[i]) {
			out[i] = &in[i]
		}
	}
	return out
}
