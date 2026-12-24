package notices

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/points"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

var src = registry.PointSource{FlowID: "f", NodeID: "n"}

func texts(list []Notice) []string {
	out := []string{}
	for _, n := range list {
		out = append(out, n.Text)
	}
	return out
}

func TestNotices(t *testing.T) {
	m := NewManager()
	changed, stop := m.Watch()
	defer stop()
	require.NoError(t, m.PostNotice(src, registry.Notice{Key: "door", Text: "open"}))
	require.NoError(t, m.PostNotice(src, registry.Notice{Text: "alone", Level: "alarm"}))
	require.NoError(t, m.PostNotice(src, registry.Notice{Key: "door", Text: "still open"}))
	assert.Len(t, changed, 1)
	assert.Equal(t, []string{"alone", "still open"}, texts(m.List("home", "", false)))

	other := registry.PointSource{FlowID: "f", NodeID: "other"}
	m.WithdrawNotices(other, "")
	m.WithdrawNotices(src, "door")
	assert.Equal(t, []string{"alone"}, texts(m.List("home", "", false)))
	m.WithdrawNotices(src, "")
	assert.Empty(t, m.List("home", "", false))

	for _, bad := range []registry.Notice{{}, {Text: "x", Level: "loud"}, {Text: strings.Repeat("x", maxText+1)}, {Text: "x", For: -1}} {
		assert.ErrorIs(t, m.PostNotice(src, bad), ErrInvalid)
	}
	for i := range maxNotices + 1 {
		require.NoError(t, m.PostNotice(src, registry.Notice{Text: strconv.Itoa(i)}))
	}
	list := m.List("home", "", false)
	assert.Len(t, list, maxNotices)
	assert.Equal(t, "1", list[0].Text)
}

func TestAudience(t *testing.T) {
	m := NewManager()
	for _, a := range []registry.Audience{{}, {Dashboard: "home"}, {User: "ada"}, {Dashboard: "garden", User: "ada"}} {
		require.NoError(t, m.PostNotice(src, registry.Notice{Audience: a, Text: a.Dashboard + "/" + a.User}))
	}
	assert.Equal(t, []string{"/", "home/"}, texts(m.List("home", "", true)))
	assert.Equal(t, []string{"/", "home/", "/ada"}, texts(m.List("home", "ada", true)))
	assert.Equal(t, []string{"/", "/ada", "garden/ada"}, texts(m.List("garden", "ada", true)))
}

func TestNoticeEndsByItself(t *testing.T) {
	m := NewManager()
	require.NoError(t, m.PostNotice(src, registry.Notice{Text: "short", For: 20 * time.Millisecond}))
	assert.False(t, m.List("home", "", false)[0].Until.IsZero())
	assert.Eventually(t, func() bool { return len(m.List("home", "", false)) == 0 }, time.Second, time.Millisecond)
}

func TestQuestion(t *testing.T) {
	m := NewManager()
	answers := make(chan *registry.Answer, 5)
	done := func(a *registry.Answer) { answers <- a }
	_, err := m.Ask(src, registry.Question{Audience: registry.Audience{User: "ada"}, Text: "?", Kind: registry.QuestionYesNo, For: time.Minute}, done)
	require.NoError(t, err)
	assert.Empty(t, m.List("home", "ada", false), "only for somebody who may answer")
	assert.Empty(t, m.List("home", "bob", true))
	id := m.List("home", "ada", true)[0].ID
	assert.ErrorIs(t, m.Answer(id, "home", "bob", true), ErrClosed)
	assert.ErrorIs(t, m.Answer(id, "home", "ada", "yes"), points.ErrValue)
	require.NoError(t, m.Answer(id, "home", "ada", false))
	assert.ErrorIs(t, m.Answer(id, "home", "ada", true), ErrClosed, "the first answer counts")
	a := <-answers
	assert.Equal(t, false, a.Value)
	assert.Equal(t, "ada", a.User)

	// Nobody answers.
	_, err = m.Ask(src, registry.Question{Text: "?", Kind: registry.QuestionChoice, Options: []string{"a", "b"}, For: 10 * time.Millisecond}, done)
	require.NoError(t, err)
	assert.Nil(t, <-answers)

	// Taken back.
	withdraw, err := m.Ask(src, registry.Question{Text: "?", Kind: registry.QuestionYesNo, For: 20 * time.Millisecond}, done)
	require.NoError(t, err)
	m.WithdrawNotices(src, "")
	assert.Len(t, m.List("home", "", true), 1, "a question is no notice")
	withdraw()
	withdraw()
	time.Sleep(40 * time.Millisecond)
	assert.Empty(t, answers)

	for _, q := range []registry.Question{
		{Kind: registry.QuestionYesNo, For: time.Second},
		{Text: "?", For: time.Second},
		{Text: "?", Kind: registry.QuestionYesNo},
		{Text: "?", Kind: registry.QuestionChoice, For: time.Second},
		{Text: "?", Kind: registry.QuestionForm, For: time.Second},
	} {
		_, err := m.Ask(src, q, done)
		assert.ErrorIs(t, err, ErrInvalid)
	}
	for range maxQuestions {
		_, err = m.Ask(src, registry.Question{Text: "?", Kind: registry.QuestionYesNo, For: time.Minute}, done)
		require.NoError(t, err)
	}
	_, err = m.Ask(src, registry.Question{Text: "?", Kind: registry.QuestionYesNo, For: time.Minute}, done)
	assert.Error(t, err)
}

func TestAcknowledge(t *testing.T) {
	m := NewManager()
	var by []registry.Answer
	at := time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)
	post := func(key string) {
		require.NoError(t, m.PostNotice(src, registry.Notice{Key: key, Text: key, At: at, Acknowledge: func(a registry.Answer) { by = append(by, a) }}))
	}
	post("a")
	assert.False(t, m.List("home", "", false)[0].Acknowledge, "only who may operate gets the button")
	n := m.List("home", "", true)[0]
	assert.True(t, n.Acknowledge)
	assert.Equal(t, at, n.At)

	assert.ErrorIs(t, m.Answer(n.ID, "home", "ada", false), points.ErrValue)
	require.NoError(t, m.Answer(n.ID, "home", "ada", true))
	assert.ErrorIs(t, m.Answer(n.ID, "home", "bob", true), ErrClosed)
	require.Len(t, by, 1)
	assert.Equal(t, "ada", by[0].User)
	n = m.List("home", "", true)[0]
	assert.Equal(t, []any{false, true, "ada"}, []any{n.Acknowledge, n.Acknowledged, n.AcknowledgedBy})

	// A notice without the button cannot be acknowledged, and does not push
	// alarms out.
	for i := range maxNotices + 5 {
		require.NoError(t, m.PostNotice(src, registry.Notice{Text: strconv.Itoa(i)}))
		post(strconv.Itoa(i))
	}
	list := m.List("home", "", true)
	assert.Len(t, list, 1+maxNotices+maxNotices+5)
	for _, n := range list {
		if !n.Acknowledge && !n.Acknowledged {
			assert.ErrorIs(t, m.Answer(n.ID, "home", "ada", true), ErrClosed)
		}
	}
}
