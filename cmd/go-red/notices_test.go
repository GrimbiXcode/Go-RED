package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

func TestQuestionThroughAFlow(t *testing.T) {
	opts := dashboardOptions(t)
	e, h := newTestServerWith(t, opts)
	server := httptest.NewServer(h)
	defer server.Close()
	createFlow(t, h, "house", "House")
	w := do(t, h, http.MethodPut, "/api/flows/house", map[string]any{"nodes": map[string]any{
		"i": map[string]any{"id": "i", "type": "inject", "config": map[string]any{"injectOnce": true, "payload": map[string]any{"payload": "Close the door?"}}},
		"a": map[string]any{"id": "a", "type": "ask", "config": map[string]any{}},
		"p": map[string]any{"id": "p", "type": "point", "config": map[string]any{"path": "door/answer"}},
	}, "connections": []any{
		map[string]any{"id": "1", "sourceNode": "i", "sourcePort": "output", "targetNode": "a", "targetPort": "input"},
		map[string]any{"id": "2", "sourceNode": "a", "sourcePort": "answer", "targetNode": "p", "targetPort": "input"},
	}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	conn, _, err := dialLive(t, server, "home", nil)
	require.NoError(t, err)
	assert.Empty(t, readLive(t, conn).Notices)
	require.NoError(t, e.DeployFlow("house"))

	var m dto.LiveMessage
	for m.Type != dto.LiveNotices {
		m = readLive(t, conn)
	}
	require.Len(t, m.Notices, 1)
	q := m.Notices[0]
	assert.Equal(t, "Close the door?", q.Text)
	require.NotNil(t, q.Question)
	assert.Equal(t, registry.QuestionYesNo, q.Question.Kind)

	answer := func(id string, value any) int {
		return do(t, h, "POST", "/api/dashboards/home/answers", dto.AnswerRequest{Question: id, Value: value}).Code
	}
	assert.Equal(t, http.StatusBadRequest, answer(q.ID, "maybe"))
	assert.Equal(t, http.StatusNoContent, answer(q.ID, true))
	assert.Equal(t, http.StatusNotFound, answer(q.ID, true))
	for m = readLive(t, conn); m.Type != dto.LiveNotices; m = readLive(t, conn) {
	}
	assert.Empty(t, m.Notices)
	require.Eventually(t, func() bool { p, _ := opts.Points.Get("door/answer"); return p.Value == true }, 5*time.Second, 5*time.Millisecond)
}

func TestImageOfAPoint(t *testing.T) {
	opts := dashboardOptions(t)
	_, h := newTestServerWith(t, opts)
	require.NoError(t, opts.Points.WritePoint("cam", []byte("\x89PNG\r\n\x1a\n rest"), registry.PointSource{}))
	assert.Equal(t, http.StatusNotFound, do(t, h, "GET", "/api/dashboards/home/image?point=cam", nil).Code)
	w := do(t, h, "POST", "/api/dashboards/home/tiles", dto.AddTileRequest{Point: "cam"})
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"size":"large"`)
	for _, path := range []string{"/api/dashboards/home/image?point=cam", "/api/point-image/cam"} {
		w := do(t, h, "GET", path, nil)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "image/png", w.Header().Get("Content-Type"))
		assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	}
	assert.Equal(t, http.StatusNotFound, do(t, h, "GET", "/api/point-image/none", nil).Code)
}
