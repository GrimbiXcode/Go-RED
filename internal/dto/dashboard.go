package dto

import (
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/dashboard"
	"github.com/GrimbiXcode/Go-RED/internal/notices"
	"github.com/GrimbiXcode/Go-RED/internal/points"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/timeline"
)

// PointLimits are the values from which a number is a warning or an alarm.
type PointLimits struct {
	AlarmLow  *float64 `json:"alarmLow,omitempty"`
	WarnLow   *float64 `json:"warnLow,omitempty"`
	WarnHigh  *float64 `json:"warnHigh,omitempty"`
	AlarmHigh *float64 `json:"alarmHigh,omitempty"`
}

// PointRange is the scale of a number.
type PointRange struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

// PointDefinition describes a data point (POST /api/points,
// PUT /api/points/{path}).
type PointDefinition struct {
	Path      string      `json:"path"`
	Name      string      `json:"name,omitempty"`
	Kind      points.Kind `json:"kind"`
	Unit      string      `json:"unit,omitempty"`
	Decimals  *int        `json:"decimals,omitempty"`
	TrueText  string      `json:"trueText,omitempty"`
	FalseText string      `json:"falseText,omitempty"`
	Limits    PointLimits `json:"limits"`
	// Columns are the columns of a table in their order; without them every
	// property of the rows is one.
	Columns       []PointColumn `json:"columns,omitempty"`
	Range         *PointRange   `json:"range,omitempty"`
	ExpectedEvery int           `json:"expectedEvery,omitempty"`
	// History is for how many days the values are kept, 0 for none.
	History int `json:"history,omitempty"`
	// Control makes the point operable.
	Control *PointControl `json:"control,omitempty"`
}

// PointColumn is a column of a table.
type PointColumn struct {
	Key   string `json:"key"`
	Label string `json:"label,omitempty"`
}

// FormField is a field of a form control or of a question.
type FormField struct {
	Name     string                 `json:"name"`
	Label    string                 `json:"label,omitempty"`
	Kind     registry.FormFieldKind `json:"kind"`
	Required bool                   `json:"required,omitempty"`
	Options  []string               `json:"options,omitempty"`
}

// PointOption is one choice of a select control.
type PointOption struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
}

// PointControl is how a point is operated. A switch needs a boolean, a
// slider a number, a select a text; a button or a form goes with any kind.
type PointControl struct {
	Kind    points.ControlKind `json:"kind"`
	Label   string             `json:"label,omitempty"`
	Min     float64            `json:"min,omitempty"`
	Max     float64            `json:"max,omitempty"`
	Step    float64            `json:"step,omitempty"`
	Options []PointOption      `json:"options,omitempty"`
	Fields  []FormField        `json:"fields,omitempty"`
	// NoFeedback: a command becomes the value as soon as a flow took it.
	NoFeedback bool `json:"noFeedback,omitempty"`
	// Timeout is how many seconds the device has to confirm; 0 means 5.
	Timeout int `json:"timeout,omitempty"`
	// Guard asks for a confirmation or a long press.
	Guard points.Guard `json:"guard,omitempty"`
}

// PointCommand is the last command of a point.
type PointCommand struct {
	ID     uint64               `json:"id"`
	Value  any                  `json:"value"`
	User   string               `json:"user,omitempty"`
	At     string               `json:"at"`
	Status points.CommandStatus `json:"status"`
	// Timeout is how many seconds after At a pending command fails.
	Timeout int `json:"timeout"`
}

// CommandRequest operates a point that the dashboard shows
// (POST /api/dashboards/{id}/commands).
type CommandRequest struct {
	Point string `json:"point"`
	// Value is what the point shall be; a button ignores it, a form takes an
	// object with its fields.
	Value any `json:"value,omitempty"`
	// IssuedAt is when the user acted, by the server's clock (serverTime of
	// the live messages). The server refuses a command that arrives late.
	IssuedAt string `json:"issuedAt,omitempty"`
}

// PointSource is the node that writes a data point.
type PointSource struct {
	FlowID   string `json:"flowId"`
	FlowName string `json:"flowName"`
	NodeID   string `json:"nodeId"`
	NodeName string `json:"nodeName,omitempty"`
}

// PointState is a data point with its current value.
type PointState struct {
	Path string `json:"path"`
	// Name is the label to show.
	Name string `json:"name"`
	// Kind is the kind of the current value, "auto" while there is none
	// and the definition does not say.
	Kind points.Kind `json:"kind"`
	// Value is a number, a boolean, a text, the rows of a table or the ID of
	// an image (GET /api/dashboards/{id}/image); null means there is none.
	Value any `json:"value"`
	// UpdatedAt is when the value was written, empty without a value.
	UpdatedAt string `json:"updatedAt,omitempty"`
	// StaleAfter is the age in seconds from which the value is stale; 0
	// means never.
	StaleAfter float64      `json:"staleAfter"`
	Level      points.Level `json:"level"`
	// Limit is the limit a warning or alarm reached, LimitHigh whether it
	// is an upper one.
	Limit     *float64 `json:"limit,omitempty"`
	LimitHigh bool     `json:"limitHigh,omitempty"`
	// Active says a running node writes the point.
	Active bool         `json:"active"`
	Source *PointSource `json:"source,omitempty"`
	// Defined is false for a point that a node writes without a definition.
	Defined    bool            `json:"defined"`
	Definition PointDefinition `json:"definition"`
	// Listening says that a running flow takes commands for the point.
	Listening bool `json:"listening,omitempty"`
	// Command is the last command since the server started.
	Command *PointCommand `json:"command,omitempty"`
}

// CustomTile is the content of a tile that somebody wrote. Its HTML runs in
// a sandbox and sees nothing but the values of Points.
type CustomTile struct {
	Name   string   `json:"name,omitempty"`
	HTML   string   `json:"html"`
	Points []string `json:"points"`
}

// DashboardTile shows one data point, or custom content; then Point is empty.
type DashboardTile struct {
	ID    string         `json:"id"`
	Point string         `json:"point"`
	Size  dashboard.Size `json:"size"`
	// View is how the point is shown: "" is its control, or else its value.
	View dashboard.View `json:"view,omitempty"`
	// First moves the tile to the top on a small screen.
	First  bool        `json:"first,omitempty"`
	Custom *CustomTile `json:"custom,omitempty"`
}

// DashboardSection is a titled group of tiles.
type DashboardSection struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Tiles []DashboardTile `json:"tiles"`
}

// Dashboard is a page of sections (GET /api/dashboards/{id}).
type Dashboard struct {
	ID       string             `json:"id"`
	Name     string             `json:"name"`
	Revision int                `json:"revision"`
	Sections []DashboardSection `json:"sections"`
}

// DashboardSummary is one entry of GET /api/dashboards.
type DashboardSummary struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Tiles int    `json:"tiles"`
}

// DashboardRequest publishes a dashboard as a whole
// (PUT /api/dashboards/{id}) or creates one (POST /api/dashboards, where
// only Name is needed).
type DashboardRequest struct {
	Name string `json:"name"`
	// Revision is the one the changes are based on; another one on the
	// server is answered with 409.
	Revision int                `json:"revision"`
	Sections []DashboardSection `json:"sections"`
}

// DashboardExport is a dashboard with the definitions of its points
// (GET /api/dashboards/{id}/export, POST /api/dashboards/import).
type DashboardExport struct {
	// Type is always "go-red-dashboard".
	Type          string            `json:"type"`
	SchemaVersion int               `json:"schemaVersion"`
	Dashboard     Dashboard         `json:"dashboard"`
	Points        []PointDefinition `json:"points"`
}

// DashboardImport answers POST /api/dashboards/import. An import never
// changes a point that is defined already.
type DashboardImport struct {
	Dashboard Dashboard `json:"dashboard"`
	// Created are the points that were defined by the import.
	Created []string `json:"created"`
	// Kept are the points that exist with another definition.
	Kept []string `json:"kept"`
}

// PointNode is a node that writes to a point or takes its commands.
type PointNode struct {
	FlowID   string `json:"flowId"`
	FlowName string `json:"flowName"`
	// Subflow says that FlowID is a subflow.
	Subflow  bool   `json:"subflow,omitempty"`
	NodeID   string `json:"nodeId"`
	NodeName string `json:"nodeName"`
	NodeType string `json:"nodeType"`
}

// PointUsage says where a point is used (GET /api/point-usage).
type PointUsage struct {
	Path       string             `json:"path"`
	Nodes      []PointNode        `json:"nodes"`
	Dashboards []DashboardSummary `json:"dashboards"`
}

// AddTileRequest puts a data point on a dashboard
// (POST /api/dashboards/{id}/tiles).
type AddTileRequest struct {
	Point string `json:"point"`
	// Section is the name of the section; it is created if needed.
	Section string         `json:"section"`
	Size    dashboard.Size `json:"size,omitempty"`
}

// LoggedCommand is an entry of GET /api/dashboards/{id}/commands: who
// operated a point, when, and what became of it.
type LoggedCommand struct {
	Value any `json:"value"`
	// User is a user or a device; empty without a login.
	User   string               `json:"user,omitempty"`
	At     string               `json:"at"`
	Status points.CommandStatus `json:"status"`
}

// CommandsToWire converts the log of a point.
func CommandsToWire(list []timeline.Command) []LoggedCommand {
	out := make([]LoggedCommand, len(list))
	for i, c := range list {
		out[i] = LoggedCommand{Value: c.Value, User: c.User, At: c.At.Format(timeMillis), Status: points.CommandStatus(c.Status)}
	}
	return out
}

// PointSpan is a time in which a boolean had one value.
type PointSpan struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
	On   bool  `json:"on"`
}

// PointHistory is what a point was (GET /api/point-history/{path},
// GET /api/dashboards/{id}/history). Times are ms since 1970. A number fills
// times, mean, min and max, which have the same length; null means that
// nothing is known until the next time. A boolean fills spans and onMs.
type PointHistory struct {
	From  int64       `json:"from"`
	To    int64       `json:"to"`
	Times []int64     `json:"times"`
	Mean  []*float64  `json:"mean"`
	Min   []*float64  `json:"min"`
	Max   []*float64  `json:"max"`
	Spans []PointSpan `json:"spans"`
	OnMs  int64       `json:"onMs"`
}

// LiveMessageType is the type of a message on the dashboard socket.
type LiveMessageType string

// The messages of the dashboard socket.
const (
	LiveSnapshot LiveMessageType = "snapshot"
	LivePoints   LiveMessageType = "points"
	LiveAlive    LiveMessageType = "alive"
	LiveNotices  LiveMessageType = "notices"
)

// LiveMessageTypes are all types, for the generated wire types.
var LiveMessageTypes = []string{string(LiveSnapshot), string(LivePoints), string(LiveAlive), string(LiveNotices)}

// LiveMessage is what GET /api/dashboards/{id}/live sends: a snapshot with
// the dashboard and all its points after connecting and whenever the
// dashboard changes, the points that changed, the notices when they change, and a sign of life every few
// seconds: a browser is not told when its network is gone.
type LiveMessage struct {
	Type LiveMessageType `json:"type"`
	// ServerTime lets the browser work out ages without trusting its clock.
	ServerTime string       `json:"serverTime"`
	Dashboard  *Dashboard   `json:"dashboard,omitempty"`
	Points     []PointState `json:"points"`
	// Notices are all notices and questions for this user, in a snapshot and
	// a message of type notices; missing means none.
	Notices []Notice `json:"notices,omitempty"`
}

// Question is how a notice is answered: yesno with true or false, choice
// with one of Options, form with an object of Fields.
type Question struct {
	Kind    registry.QuestionKind `json:"kind"`
	Options []string              `json:"options,omitempty"`
	Fields  []FormField           `json:"fields,omitempty"`
}

// Notice is something a flow tells or, with Question, asks.
type Notice struct {
	ID    string        `json:"id"`
	Level notices.Level `json:"level"`
	Title string        `json:"title,omitempty"`
	Text  string        `json:"text,omitempty"`
	At    string        `json:"at"`
	// Until is when it ends by itself, empty if it does not.
	Until    string    `json:"until,omitempty"`
	Question *Question `json:"question,omitempty"`
	// Acknowledge asks for an acknowledgement (AnswerRequest with the ID and
	// true). Acknowledged says that there is one, AcknowledgedBy from whom.
	Acknowledge    bool   `json:"acknowledge,omitempty"`
	Acknowledged   bool   `json:"acknowledged,omitempty"`
	AcknowledgedBy string `json:"acknowledgedBy,omitempty"`
}

// AnswerRequest answers a question or acknowledges a notice (POST
// /api/dashboards/{id}/answers).
type AnswerRequest struct {
	Question string `json:"question"`
	Value    any    `json:"value"`
}

// NoticesToWire converts notices.
func NoticesToWire(list []notices.Notice) []Notice {
	out := make([]Notice, len(list))
	for i, n := range list {
		out[i] = Notice{
			ID: n.ID, Level: n.Level, Title: n.Title, Text: n.Text, At: n.At.Format(timeMillis),
			Acknowledge: n.Acknowledge, Acknowledged: n.Acknowledged, AcknowledgedBy: n.AcknowledgedBy,
		}
		if !n.Until.IsZero() {
			out[i].Until = n.Until.Format(timeMillis)
		}
		if q := n.Question; q != nil {
			out[i].Question = &Question{Kind: q.Kind, Options: q.Options, Fields: fieldsToWire(q.Fields)}
		}
	}
	return out
}

func fieldsToWire(in []registry.FormField) []FormField {
	var out []FormField
	for _, f := range in {
		out = append(out, FormField(f))
	}
	return out
}

// DashboardToWire converts a dashboard.
func DashboardToWire(d dashboard.Dashboard) Dashboard {
	out := Dashboard{ID: d.ID, Name: d.Name, Revision: d.Revision, Sections: make([]DashboardSection, len(d.Sections))}
	for i, s := range d.Sections {
		tiles := make([]DashboardTile, len(s.Tiles))
		for j, t := range s.Tiles {
			tiles[j] = DashboardTile{ID: t.ID, Point: t.Point, Size: t.Size, View: t.View, First: t.First, Custom: (*CustomTile)(t.Custom)}
		}
		out.Sections[i] = DashboardSection{ID: s.ID, Name: s.Name, Tiles: tiles}
	}
	return out
}

// SectionsFromWire converts the sections of a dashboard.
func SectionsFromWire(in []DashboardSection) []dashboard.Section {
	out := make([]dashboard.Section, len(in))
	for i, s := range in {
		tiles := make([]dashboard.Tile, len(s.Tiles))
		for j, t := range s.Tiles {
			tiles[j] = dashboard.Tile{ID: t.ID, Point: t.Point, Size: t.Size, View: t.View, First: t.First, Custom: (*dashboard.Custom)(t.Custom)}
		}
		out[i] = dashboard.Section{ID: s.ID, Name: s.Name, Tiles: tiles}
	}
	return out
}

// PointToWire converts a point; flowName resolves the name of its flow.
func PointToWire(p points.Point, flowName func(id string) (string, bool)) PointState {
	d := p.Definition
	out := PointState{
		Path: p.Path, Name: d.Label(), Kind: p.Shows, Value: p.Value, StaleAfter: d.StaleAfter(),
		Active: p.Active, Defined: p.Defined,
		Definition: DefinitionToWire(d), Listening: p.Listening,
	}
	if cmd := p.Command; cmd != nil && d.Control != nil {
		out.Command = &PointCommand{
			ID: cmd.ID, Value: cmd.Value, User: cmd.User, At: cmd.At.Format(timeMillis),
			Status: cmd.Status, Timeout: int(d.Control.Wait() / time.Second),
		}
	}
	out.Level, out.Limit, out.LimitHigh = d.Limits.Judge(p.Value)
	if p.Value != nil {
		out.UpdatedAt = p.UpdatedAt.Format(timeMillis)
	}
	if p.Source.FlowID != "" {
		out.Source = &PointSource{FlowID: p.Source.FlowID, NodeID: p.Source.NodeID, NodeName: p.Source.NodeName}
		out.Source.FlowName, _ = flowName(p.Source.FlowID)
	}
	return out
}

// DefinitionToWire converts a definition.
func DefinitionToWire(d points.Definition) PointDefinition {
	out := PointDefinition{
		Path: d.Path, Name: d.Name, Kind: d.Kind, Unit: d.Unit, Decimals: d.Decimals, TrueText: d.TrueText,
		FalseText: d.FalseText, Limits: PointLimits(d.Limits), ExpectedEvery: d.ExpectedEvery, History: d.History,
	}
	for _, c := range d.Columns {
		out.Columns = append(out.Columns, PointColumn(c))
	}
	if d.Range != nil {
		out.Range = &PointRange{Min: d.Range.Min, Max: d.Range.Max}
	}
	if c := d.Control; c != nil {
		w := PointControl{
			Kind: c.Kind, Label: c.Label, Min: c.Min, Max: c.Max, Step: c.Step,
			NoFeedback: c.NoFeedback, Timeout: c.Timeout, Guard: c.Guard, Fields: fieldsToWire(c.Fields),
		}
		for _, o := range c.Options {
			w.Options = append(w.Options, PointOption(o))
		}
		out.Control = &w
	}
	return out
}

// PointFromWire converts a definition.
func PointFromWire(d PointDefinition) points.Definition {
	def := points.Definition{
		Path: d.Path, Name: d.Name, Kind: d.Kind, Unit: d.Unit, Decimals: d.Decimals, TrueText: d.TrueText,
		FalseText: d.FalseText, Limits: points.Limits(d.Limits), ExpectedEvery: d.ExpectedEvery, History: d.History,
	}
	if c := d.Control; c != nil {
		def.Control = &points.Control{
			Kind: c.Kind, Label: c.Label, Min: c.Min, Max: c.Max, Step: c.Step,
			NoFeedback: c.NoFeedback, Timeout: c.Timeout, Guard: c.Guard,
		}
		for _, o := range c.Options {
			def.Control.Options = append(def.Control.Options, points.Option(o))
		}
		for _, f := range c.Fields {
			def.Control.Fields = append(def.Control.Fields, registry.FormField(f))
		}
	}
	for _, c := range d.Columns {
		def.Columns = append(def.Columns, points.Column(c))
	}
	if d.Range != nil {
		def.Range = &points.Range{Min: d.Range.Min, Max: d.Range.Max}
	}
	return def
}

// timeMillis is RFC 3339 with milliseconds.
const timeMillis = "2006-01-02T15:04:05.000Z07:00"
