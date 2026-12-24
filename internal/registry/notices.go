package registry

import (
	"errors"
	"time"
)

// FormField is one field of a form that somebody fills in on a dashboard.
type FormField struct {
	// Name is the key of the field in the result.
	Name string `json:"name"`
	// Label is what to show; empty means the name.
	Label    string        `json:"label,omitempty"`
	Kind     FormFieldKind `json:"kind"`
	Required bool          `json:"required,omitempty"`
	// Options are the choices of a select.
	Options []string `json:"options,omitempty"`
}

// FormFieldKind says what a field takes.
type FormFieldKind string

// The kinds of a field. A date is a text, "2006-01-02".
const (
	FieldText    FormFieldKind = "text"
	FieldNumber  FormFieldKind = "number"
	FieldBoolean FormFieldKind = "boolean"
	FieldSelect  FormFieldKind = "select"
	FieldDate    FormFieldKind = "date"
)

// FormFieldKinds are all kinds, for schemas and the generated wire types.
var FormFieldKinds = []string{string(FieldText), string(FieldNumber), string(FieldBoolean), string(FieldSelect), string(FieldDate)}

// Audience is who sees a notice or a question. Empty fields mean everybody.
type Audience struct {
	// Dashboard is the ID of a dashboard.
	Dashboard string
	// User is the name of a user or a paired device.
	User string
}

// Notice is a message to the people in front of the dashboards.
type Notice struct {
	Audience
	// Key identifies the notice within its node: another one with the same
	// key replaces it. Empty means that it stands for itself.
	Key string
	// Level is "info" (default), "warning" or "alarm".
	Level       string
	Title, Text string
	// For is how long the notice is shown; 0 means until it is withdrawn.
	For time.Duration
	// At is when it happened; zero means now.
	At time.Time
	// Acknowledge, if set, gives the notice a button for people who may
	// operate the dashboard. It is called once, with who pressed it, and
	// must not block; the node then posts what the notice says from now on.
	Acknowledge func(Answer)
	// AcknowledgedBy names who acknowledged; Acknowledged alone means
	// somebody without a name.
	Acknowledged   bool
	AcknowledgedBy string
}

// QuestionKind is how a question is answered.
type QuestionKind string

// The kinds of a question and the value of the answer: a bool, one of the
// options, or a map with the fields.
const (
	QuestionYesNo  QuestionKind = "yesno"
	QuestionChoice QuestionKind = "choice"
	QuestionForm   QuestionKind = "form"
)

// QuestionKinds are all kinds, for schemas and the generated wire types.
var QuestionKinds = []string{string(QuestionYesNo), string(QuestionChoice), string(QuestionForm)}

// Question asks the people in front of the dashboards. The first answer
// counts.
type Question struct {
	Audience
	Title, Text string
	Kind        QuestionKind
	// Options are the choices of QuestionChoice.
	Options []string
	// Fields are the fields of QuestionForm.
	Fields []FormField
	// For is how long the question stands.
	For time.Duration
}

// Answer is what somebody answered.
type Answer struct {
	Value any
	User  string
	At    time.Time
}

// NoticeSink shows notices and questions on the dashboards
// (internal/notices).
type NoticeSink interface {
	PostNotice(src PointSource, n Notice) error
	// WithdrawNotices takes back the notices of a node: those with this key,
	// or with an empty key all.
	WithdrawNotices(src PointSource, key string)
	// Ask shows a question. done is called once, with nil when nobody
	// answered in time, unless withdraw was called before.
	Ask(src PointSource, q Question, done func(*Answer)) (withdraw func(), err error)
}

// Notify shows a notice on the dashboards.
func (r *NodeRuntime) Notify(n Notice) error {
	if r == nil || r.opts.Notices == nil {
		return nil
	}
	return r.opts.Notices.PostNotice(r.pointSource(), n)
}

// WithdrawNotices takes back the notices of this node with the key, or all
// for an empty key. A node does this when it stops: nobody else would.
func (r *NodeRuntime) WithdrawNotices(key string) {
	if r != nil && r.opts.Notices != nil {
		r.opts.Notices.WithdrawNotices(r.pointSource(), key)
	}
}

// Ask shows a question on the dashboards; see NoticeSink.
func (r *NodeRuntime) Ask(q Question, done func(*Answer)) (withdraw func(), err error) {
	if r == nil || r.opts.Notices == nil {
		return nil, errors.New("this server has no dashboards")
	}
	return r.opts.Notices.Ask(r.pointSource(), q, done)
}
