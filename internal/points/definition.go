// Package points holds the data points of the dashboards: named values on
// the server that flows write (the "point" node) and dashboards show. A
// point is independent of who writes or shows it.
//
// Definitions (name, kind, unit, limits, ...) are stored in
// <dataDir>/points.json. Values live in memory only: after a restart a
// point has no value until its flow writes one, so an old value is never
// mistaken for a current one. What a point was before is kept apart, in
// internal/timeline, if its definition asks for it.
package points

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/GrimbiXcode/Go-RED/internal/timeline"
)

// Kind says what values a point holds and so how they are shown.
type Kind string

// The kinds of a point. KindAuto follows the values that arrive.
const (
	KindAuto    Kind = "auto"
	KindNumber  Kind = "number"
	KindBoolean Kind = "boolean"
	KindText    Kind = "text"
	KindTable   Kind = "table"
	KindImage   Kind = "image"
)

// Kinds are all kinds, for the generated wire types.
var Kinds = []string{string(KindAuto), string(KindNumber), string(KindBoolean), string(KindText), string(KindTable), string(KindImage)}

// Limits are the values from which a number is a warning or an alarm. A
// nil limit is not set.
type Limits struct {
	AlarmLow  *float64 `json:"alarmLow,omitempty"`
	WarnLow   *float64 `json:"warnLow,omitempty"`
	WarnHigh  *float64 `json:"warnHigh,omitempty"`
	AlarmHigh *float64 `json:"alarmHigh,omitempty"`
}

// Range is where the values of a number normally are: the scale of a bar.
type Range struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

// Definition describes a point.
type Definition struct {
	// Path identifies the point, e.g. "livingroom/temperature".
	Path string `json:"path"`
	// Name is the label; empty means the last part of the path.
	Name string `json:"name,omitempty"`
	Kind Kind   `json:"kind"`
	Unit string `json:"unit,omitempty"`
	// Decimals is how many decimal places a number is shown with; nil shows
	// it as it is.
	Decimals *int `json:"decimals,omitempty"`
	// TrueText and FalseText replace "On" and "Off" for a boolean.
	TrueText  string `json:"trueText,omitempty"`
	FalseText string `json:"falseText,omitempty"`
	Limits    Limits `json:"limits"`
	// Columns are the columns of a table in their order; without them every
	// property of the rows is one.
	Columns []Column `json:"columns,omitempty"`
	// Range is nil when it is not known.
	Range *Range `json:"range,omitempty"`
	// ExpectedEvery is the period in seconds in which a new value should
	// arrive; 0 means there is none, and the value never goes stale.
	ExpectedEvery int `json:"expectedEvery,omitempty"`
	// History is for how many days the values are kept; 0 keeps none. Only
	// numbers and booleans have a history.
	History int `json:"history,omitempty"`
	// Control makes the point operable; nil means that it only shows.
	Control *Control `json:"control,omitempty"`
}

// Errors of this package.
var (
	ErrPath     = errors.New("invalid point path: use letters, digits, spaces and . _ - ( ), and / between the parts")
	ErrInvalid  = errors.New("invalid point")
	ErrNotFound = errors.New("point not found")
	ErrExists   = errors.New("a point with this path exists already")
	// ErrNoControl, ErrValue, ErrNoListener and ErrPending refuse a command.
	ErrNoControl  = errors.New("this point cannot be operated")
	ErrValue      = errors.New("this value does not fit the control")
	ErrNoListener = errors.New("no running flow takes commands for this point")
	ErrPending    = errors.New("the same command is still being carried out")
)

const (
	maxDepth    = 6
	maxPath     = 160
	maxLabel    = 120
	maxUnit     = 20
	maxDecimals = 6
	maxExpected = 366 * 24 * 3600
)

var segment = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{M}\p{N} ._()-]*$`)

// ValidPath checks a point path.
func ValidPath(path string) error {
	if utf8.RuneCountInString(path) > maxPath {
		return ErrPath
	}
	parts := strings.Split(path, "/")
	if len(parts) > maxDepth {
		return ErrPath
	}
	for _, p := range parts {
		if !segment.MatchString(p) || strings.HasSuffix(p, " ") {
			return ErrPath
		}
	}
	return nil
}

// Validate checks d; the error is fit for the user.
func (d *Definition) Validate() error {
	if err := ValidPath(d.Path); err != nil {
		return err
	}
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
	}
	switch d.Kind {
	case "":
		d.Kind = KindAuto
	case KindAuto, KindNumber, KindBoolean, KindText, KindTable, KindImage:
	default:
		return bad("unknown kind")
	}
	for _, s := range []string{d.Name, d.TrueText, d.FalseText} {
		if utf8.RuneCountInString(s) > maxLabel {
			return bad("a name may have at most %d characters", maxLabel)
		}
	}
	if utf8.RuneCountInString(d.Unit) > maxUnit {
		return bad("the unit may have at most %d characters", maxUnit)
	}
	if d.Decimals != nil && (*d.Decimals < 0 || *d.Decimals > maxDecimals) {
		return bad("decimals must be between 0 and %d", maxDecimals)
	}
	if len(d.Columns) > maxColumns {
		return bad("a table may have at most %d columns", maxColumns)
	}
	for i, c := range d.Columns {
		if c.Key == "" || utf8.RuneCountInString(c.Key) > maxLabel || utf8.RuneCountInString(c.Label) > maxLabel ||
			slices.ContainsFunc(d.Columns[:i], func(o Column) bool { return o.Key == c.Key }) {
			return bad("the columns of a table need different properties of at most %d characters", maxLabel)
		}
	}
	if d.ExpectedEvery < 0 || d.ExpectedEvery > maxExpected {
		return bad("expectedEvery must be between 0 and %d seconds", maxExpected)
	}
	if d.History < 0 || d.History > timeline.MaxDays {
		return bad("history must be between 0 and %d days", timeline.MaxDays)
	}
	// From low to high; every pair, so a gap in between hides nothing.
	order := []*float64{d.Limits.AlarmLow, d.Limits.WarnLow, d.Limits.WarnHigh, d.Limits.AlarmHigh}
	last := math.Inf(-1)
	for _, l := range order {
		if l == nil {
			continue
		}
		if math.IsNaN(*l) || math.IsInf(*l, 0) {
			return bad("a limit is not a number")
		}
		if *l < last {
			return bad("limits must rise: alarm low, warning low, warning high, alarm high")
		}
		last = *l
	}
	if r := d.Range; r != nil {
		if math.IsNaN(r.Min) || math.IsInf(r.Min, 0) || math.IsNaN(r.Max) || math.IsInf(r.Max, 0) || r.Min >= r.Max {
			return bad("the range needs a minimum below its maximum")
		}
	}
	return d.validateControl(bad)
}

// Label is the name to show.
func (d *Definition) Label() string {
	if d.Name != "" {
		return d.Name
	}
	return d.Path[strings.LastIndex(d.Path, "/")+1:]
}

// StaleAfter is the age in seconds from which a value is stale: one and a
// half periods, so a sensor that is a little late does not flicker. 0 means
// never.
func (d *Definition) StaleAfter() float64 { return float64(d.ExpectedEvery) * 1.5 }

// Level is how a value stands to the limits.
type Level string

// The levels.
const (
	LevelNormal  Level = "normal"
	LevelWarning Level = "warning"
	LevelAlarm   Level = "alarm"
)

// Levels are all levels, for the generated wire types.
var Levels = []string{string(LevelNormal), string(LevelWarning), string(LevelAlarm)}

// Judge compares a value with the limits. For a warning or alarm it also
// returns the limit that was reached and whether it is an upper one.
func (l Limits) Judge(value any) (level Level, limit *float64, high bool) {
	v, ok := value.(float64)
	switch {
	case !ok:
	case l.AlarmHigh != nil && v >= *l.AlarmHigh:
		return LevelAlarm, l.AlarmHigh, true
	case l.AlarmLow != nil && v <= *l.AlarmLow:
		return LevelAlarm, l.AlarmLow, false
	case l.WarnHigh != nil && v >= *l.WarnHigh:
		return LevelWarning, l.WarnHigh, true
	case l.WarnLow != nil && v <= *l.WarnLow:
		return LevelWarning, l.WarnLow, false
	}
	return LevelNormal, nil, false
}
