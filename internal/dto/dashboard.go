package dto

import (
	"github.com/GrimbiXcode/Go-RED/internal/dashboard"
	"github.com/GrimbiXcode/Go-RED/internal/points"
)

// PointLimits are the values from which a number is a warning or an alarm.
type PointLimits struct {
	AlarmLow  *float64 `json:"alarmLow,omitempty"`
	WarnLow   *float64 `json:"warnLow,omitempty"`
	WarnHigh  *float64 `json:"warnHigh,omitempty"`
	AlarmHigh *float64 `json:"alarmHigh,omitempty"`
}

// PointDefinition describes a data point (POST /api/points,
// PUT /api/points/{path}).
type PointDefinition struct {
	Path          string      `json:"path"`
	Name          string      `json:"name,omitempty"`
	Kind          points.Kind `json:"kind"`
	Unit          string      `json:"unit,omitempty"`
	Decimals      *int        `json:"decimals,omitempty"`
	TrueText      string      `json:"trueText,omitempty"`
	FalseText     string      `json:"falseText,omitempty"`
	Limits        PointLimits `json:"limits"`
	ExpectedEvery int         `json:"expectedEvery,omitempty"`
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
	// Value is a number, a boolean or a text; null means there is none.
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
}

// DashboardTile shows one data point.
type DashboardTile struct {
	ID    string         `json:"id"`
	Point string         `json:"point"`
	Size  dashboard.Size `json:"size"`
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

// AddTileRequest puts a data point on a dashboard
// (POST /api/dashboards/{id}/tiles).
type AddTileRequest struct {
	Point string `json:"point"`
	// Section is the name of the section; it is created if needed.
	Section string         `json:"section"`
	Size    dashboard.Size `json:"size,omitempty"`
}

// LiveMessageType is the type of a message on the dashboard socket.
type LiveMessageType string

// The messages of the dashboard socket.
const (
	LiveSnapshot LiveMessageType = "snapshot"
	LivePoints   LiveMessageType = "points"
	LiveAlive    LiveMessageType = "alive"
)

// LiveMessageTypes are all types, for the generated wire types.
var LiveMessageTypes = []string{string(LiveSnapshot), string(LivePoints), string(LiveAlive)}

// LiveMessage is what GET /api/dashboards/{id}/live sends: a snapshot with
// the dashboard and all its points after connecting and whenever the
// dashboard changes, the points that changed, and a sign of life every few
// seconds: a browser is not told when its network is gone.
type LiveMessage struct {
	Type LiveMessageType `json:"type"`
	// ServerTime lets the browser work out ages without trusting its clock.
	ServerTime string       `json:"serverTime"`
	Dashboard  *Dashboard   `json:"dashboard,omitempty"`
	Points     []PointState `json:"points"`
}

// DashboardToWire converts a dashboard.
func DashboardToWire(d dashboard.Dashboard) Dashboard {
	out := Dashboard{ID: d.ID, Name: d.Name, Revision: d.Revision, Sections: make([]DashboardSection, len(d.Sections))}
	for i, s := range d.Sections {
		tiles := make([]DashboardTile, len(s.Tiles))
		for j, t := range s.Tiles {
			tiles[j] = DashboardTile(t)
		}
		out.Sections[i] = DashboardSection{ID: s.ID, Name: s.Name, Tiles: tiles}
	}
	return out
}

// PointToWire converts a point; flowName resolves the name of its flow.
func PointToWire(p points.Point, flowName func(id string) (string, bool)) PointState {
	d := p.Definition
	out := PointState{
		Path: p.Path, Name: d.Label(), Kind: p.Shows, Value: p.Value, StaleAfter: d.StaleAfter(),
		Active: p.Active, Defined: p.Defined,
		Definition: PointDefinition{
			Path: d.Path, Name: d.Name, Kind: d.Kind, Unit: d.Unit, Decimals: d.Decimals, TrueText: d.TrueText,
			FalseText: d.FalseText, Limits: PointLimits(d.Limits), ExpectedEvery: d.ExpectedEvery,
		},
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

// PointFromWire converts a definition.
func PointFromWire(d PointDefinition) points.Definition {
	return points.Definition{
		Path: d.Path, Name: d.Name, Kind: d.Kind, Unit: d.Unit, Decimals: d.Decimals, TrueText: d.TrueText,
		FalseText: d.FalseText, Limits: points.Limits(d.Limits), ExpectedEvery: d.ExpectedEvery,
	}
}

// timeMillis is RFC 3339 with milliseconds.
const timeMillis = "2006-01-02T15:04:05.000Z07:00"
