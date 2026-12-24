// Package notices holds what flows tell and ask the people in front of the
// dashboards: the notices of the notify node and the questions of the ask
// node. All of it lives in memory and ends with the node that sent it, so a
// dashboard never shows a question that nobody waits for any more.
package notices

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/GrimbiXcode/Go-RED/internal/points"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Level says how urgent a notice is.
type Level string

// The levels. LevelInfo is not counted in the headline of a dashboard.
const (
	LevelInfo    Level = "info"
	LevelWarning Level = "warning"
	LevelAlarm   Level = "alarm"
)

// Levels are all levels, for schemas and the generated wire types.
var Levels = []string{string(LevelInfo), string(LevelWarning), string(LevelAlarm)}

const (
	maxTitle = 200
	maxText  = 2000
	// maxNotices per node: the oldest one gives way.
	maxNotices = 20
	// maxAlarms is maxNotices for the notices that can be acknowledged.
	maxAlarms = 100
	// maxQuestions per node that wait at the same time.
	maxQuestions = 20
	// MaxQuestionTime is how long a question may stand.
	MaxQuestionTime = 24 * time.Hour
)

// Errors of this package.
var (
	// ErrClosed means that the question was answered, ran out, was taken
	// back or never was for this user.
	ErrClosed  = errors.New("this question is not open any more")
	ErrInvalid = errors.New("invalid notice")
)

// Notice is something to show.
type Notice struct {
	ID          string
	Level       Level
	Title, Text string
	At          time.Time
	// Until is when it ends by itself, zero if it does not.
	Until time.Time
	// Question is set if an answer is wanted.
	Question *registry.Question
	// Acknowledge says that somebody has to acknowledge it, Acknowledged
	// that somebody did, AcknowledgedBy who.
	Acknowledge, Acknowledged bool
	AcknowledgedBy            string
}

type entry struct {
	Notice
	audience registry.Audience
	src      registry.PointSource
	key      string
	timer    *time.Timer
	done     func(*registry.Answer)
	// ack takes the acknowledgement of a notice.
	ack func(registry.Answer)
	// alarm marks the notices of maxAlarms, also once they are acknowledged.
	alarm bool
}

// Manager keeps the notices and questions.
type Manager struct {
	mu       sync.Mutex
	entries  []*entry // in the order they came
	watchers map[chan struct{}]struct{}
}

var _ registry.NoticeSink = (*Manager)(nil)

// NewManager returns a manager.
func NewManager() *Manager { return &Manager{watchers: map[chan struct{}]struct{}{}} }

func checkText(title, text string) error {
	switch {
	case strings.TrimSpace(title) == "" && strings.TrimSpace(text) == "":
		return fmt.Errorf("%w: there is no text", ErrInvalid)
	case utf8.RuneCountInString(title) > maxTitle:
		return fmt.Errorf("%w: a title may have at most %d characters", ErrInvalid, maxTitle)
	case utf8.RuneCountInString(text) > maxText:
		return fmt.Errorf("%w: a text may have at most %d characters", ErrInvalid, maxText)
	}
	return nil
}

// PostNotice implements registry.NoticeSink.
func (m *Manager) PostNotice(src registry.PointSource, n registry.Notice) error {
	if err := checkText(n.Title, n.Text); err != nil {
		return err
	}
	level := Level(n.Level)
	if level == "" {
		level = LevelInfo
	}
	if !slices.Contains(Levels, string(level)) {
		return fmt.Errorf("%w: unknown level %q", ErrInvalid, n.Level)
	}
	if n.For < 0 {
		return fmt.Errorf("%w: the time to show it is negative", ErrInvalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if n.Key != "" {
		m.remove(func(e *entry) bool { return e.done == nil && e.src == src && e.key == n.Key })
	}
	alarm, most := n.Acknowledge != nil || n.Acknowledged, maxNotices
	if alarm {
		most = maxAlarms
	}
	own := func(e *entry) bool { return e.done == nil && e.src == src && e.alarm == alarm }
	if m.count(own) >= most {
		oldest := m.entries[slices.IndexFunc(m.entries, own)]
		m.remove(func(e *entry) bool { return e == oldest })
	}
	m.add(&entry{
		Notice: Notice{
			Level: level, Title: n.Title, Text: n.Text, At: n.At.UTC(),
			Acknowledge: n.Acknowledge != nil, Acknowledged: n.Acknowledged, AcknowledgedBy: n.AcknowledgedBy,
		},
		audience: n.Audience, src: src, key: n.Key, ack: n.Acknowledge, alarm: alarm,
	}, n.For)
	return nil
}

// WithdrawNotices implements registry.NoticeSink.
func (m *Manager) WithdrawNotices(src registry.PointSource, key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.remove(func(e *entry) bool { return e.done == nil && e.src == src && (key == "" || e.key == key) })
}

// Ask implements registry.NoticeSink.
func (m *Manager) Ask(src registry.PointSource, q registry.Question, done func(*registry.Answer)) (withdraw func(), err error) {
	if err := checkText(q.Title, q.Text); err != nil {
		return nil, err
	}
	switch q.Kind {
	case registry.QuestionYesNo:
	case registry.QuestionChoice:
		err = points.ValidateOptions(q.Options)
	case registry.QuestionForm:
		err = points.ValidateFields(q.Fields)
	default:
		err = fmt.Errorf("unknown kind %q", q.Kind)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if q.For <= 0 || q.For > MaxQuestionTime {
		return nil, fmt.Errorf("%w: a question stands for at most %s", ErrInvalid, MaxQuestionTime)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.count(func(e *entry) bool { return e.done != nil && e.src == src }) >= maxQuestions {
		return nil, fmt.Errorf("%d questions of this node wait for an answer already", maxQuestions)
	}
	e := &entry{Notice: Notice{Title: q.Title, Text: q.Text, Level: LevelInfo, Question: &q}, audience: q.Audience, src: src, done: done}
	m.add(e, q.For)
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.remove(func(o *entry) bool { return o == e })
	}, nil
}

// Answer answers a question that List shows for this dashboard and user, or
// acknowledges a notice (value true).
func (m *Manager) Answer(id, dashboard, user string, value any) error {
	m.mu.Lock()
	i := slices.IndexFunc(m.entries, func(e *entry) bool { return e.ID == id && (e.done != nil || e.ack != nil) && e.isFor(dashboard, user) })
	if i < 0 {
		m.mu.Unlock()
		return ErrClosed
	}
	e := m.entries[i]
	if ack := e.ack; ack != nil {
		if value != true {
			m.mu.Unlock()
			return points.ErrValue
		}
		e.ack, e.Acknowledge, e.Acknowledged, e.AcknowledgedBy = nil, false, true, user
		m.wake()
		m.mu.Unlock()
		ack(registry.Answer{Value: true, User: user, At: time.Now().UTC()})
		return nil
	}
	value, err := accept(e.Question, value)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	m.remove(func(o *entry) bool { return o == e })
	m.mu.Unlock()
	e.done(&registry.Answer{Value: value, User: user, At: time.Now().UTC()})
	return nil
}

func accept(q *registry.Question, value any) (any, error) {
	switch q.Kind {
	case registry.QuestionYesNo:
		if v, ok := value.(bool); ok {
			return v, nil
		}
	case registry.QuestionChoice:
		if v, ok := value.(string); ok && slices.Contains(q.Options, v) {
			return v, nil
		}
	case registry.QuestionForm:
		return points.AcceptForm(q.Fields, value)
	}
	return nil, points.ErrValue
}

// List returns what a user sees on a dashboard, in the order it came.
// Questions and the button to acknowledge are only for somebody who may answer.
func (m *Manager) List(dashboard, user string, answers bool) []Notice {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Notice
	for _, e := range m.entries {
		if e.isFor(dashboard, user) && (answers || e.Question == nil) {
			n := e.Notice
			n.Acknowledge = n.Acknowledge && answers
			out = append(out, n)
		}
	}
	return out
}

func (e *entry) isFor(dashboard, user string) bool {
	a := e.audience
	return (a.Dashboard == "" || a.Dashboard == dashboard) && (a.User == "" || a.User == user)
}

// Watch returns a channel that receives after something changed, until stop
// is called.
func (m *Manager) Watch() (changed <-chan struct{}, stop func()) {
	c := make(chan struct{}, 1)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.watchers[c] = struct{}{}
	return c, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.watchers, c)
	}
}

// The functions below need m.mu.

func (m *Manager) count(which func(*entry) bool) int {
	n := 0
	for _, e := range m.entries {
		if which(e) {
			n++
		}
	}
	return n
}

func (m *Manager) add(e *entry, life time.Duration) {
	now := time.Now().UTC()
	e.ID = uuid.NewString()
	if e.At.IsZero() {
		e.At = now
	}
	if life > 0 {
		e.Until = now.Add(life)
		e.timer = time.AfterFunc(life, func() { m.expire(e) })
	}
	m.entries = append(m.entries, e)
	m.wake()
}

func (m *Manager) remove(which func(*entry) bool) {
	before := len(m.entries)
	m.entries = slices.DeleteFunc(m.entries, func(e *entry) bool {
		if !which(e) {
			return false
		}
		if e.timer != nil {
			e.timer.Stop()
		}
		return true
	})
	if len(m.entries) != before {
		m.wake()
	}
}

func (m *Manager) wake() {
	for c := range m.watchers {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

// expire ends an entry, unless something else did in the same moment.
func (m *Manager) expire(e *entry) {
	m.mu.Lock()
	there := slices.Contains(m.entries, e)
	m.remove(func(o *entry) bool { return o == e })
	m.mu.Unlock()
	if there && e.done != nil {
		e.done(nil)
	}
}
