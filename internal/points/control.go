package points

import (
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// ControlKind is how a point is operated.
type ControlKind string

// The controls. Each works on one kind of value: a switch on a boolean, a
// slider on a number, a select on a text. A button and a form only trigger
// and go with any kind; a form also hands over its fields.
const (
	ControlSwitch ControlKind = "switch"
	ControlButton ControlKind = "button"
	ControlSlider ControlKind = "slider"
	ControlSelect ControlKind = "select"
	ControlForm   ControlKind = "form"
)

// ControlKinds are all controls, for the generated wire types.
var ControlKinds = []string{string(ControlSwitch), string(ControlButton), string(ControlSlider), string(ControlSelect), string(ControlForm)}

// Guard is what protects a control from being operated by accident. It is
// the dashboard that asks; the server cannot tell.
type Guard string

// The guards.
const (
	GuardNone    Guard = ""
	GuardConfirm Guard = "confirm"
	GuardHold    Guard = "hold"
)

// Guards are all guards, for the generated wire types.
var Guards = []string{string(GuardNone), string(GuardConfirm), string(GuardHold)}

// Option is one choice of a select.
type Option struct {
	Value string `json:"value"`
	// Label is what to show; empty means the value.
	Label string `json:"label,omitempty"`
}

// Control makes a point operable. A Control is never changed once it is
// part of a Definition.
type Control struct {
	Kind ControlKind `json:"kind"`
	// Label is the text on a button, also on the one that opens a form.
	Label string `json:"label,omitempty"`
	// Min, Max and Step are the range of a slider.
	Min  float64 `json:"min,omitempty"`
	Max  float64 `json:"max,omitempty"`
	Step float64 `json:"step,omitempty"`
	// Options are the choices of a select.
	Options []Option `json:"options,omitempty"`
	// Fields are the fields of a form.
	Fields []registry.FormField `json:"fields,omitempty"`
	// NoFeedback is for devices that do not report back: a command counts
	// as the actual value once a flow has taken it.
	NoFeedback bool `json:"noFeedback,omitempty"`
	// Timeout is how many seconds the device has to report the new value;
	// 0 means DefaultTimeout.
	Timeout int   `json:"timeout,omitempty"`
	Guard   Guard `json:"guard,omitempty"`
}

const (
	// DefaultTimeout is how many seconds a device has to confirm a command.
	DefaultTimeout = 5
	maxTimeout     = 600
	maxOptions     = 50
)

// triggers reports whether a command has no value the point could take.
func (c *Control) triggers() bool { return c.Kind == ControlButton || c.Kind == ControlForm }

// Wait is how long a command waits for its confirmation.
func (c *Control) Wait() time.Duration {
	if c.Timeout == 0 {
		return DefaultTimeout * time.Second
	}
	return time.Duration(c.Timeout) * time.Second
}

// validateControl checks the control of d and sets the kind it needs.
func (d *Definition) validateControl(bad func(string, ...any) error) error {
	c := d.Control
	if c == nil {
		return nil
	}
	needs := KindAuto
	switch c.Kind {
	case ControlSwitch:
		needs = KindBoolean
	case ControlSlider:
		needs = KindNumber
		for _, n := range []float64{c.Min, c.Max, c.Step} {
			if math.IsNaN(n) || math.IsInf(n, 0) {
				return bad("the range of a slider must be numbers")
			}
		}
		if c.Min >= c.Max {
			return bad("the slider needs a minimum below its maximum")
		}
		if c.Step <= 0 || c.Step > c.Max-c.Min {
			return bad("the step of the slider must be above 0 and fit into its range")
		}
	case ControlSelect:
		needs = KindText
		if len(c.Options) == 0 || len(c.Options) > maxOptions {
			return bad("a selection needs 1 to %d options", maxOptions)
		}
		seen := map[string]bool{}
		for _, o := range c.Options {
			if strings.TrimSpace(o.Value) == "" || seen[o.Value] {
				return bad("the options of a selection must differ and not be empty")
			}
			if utf8.RuneCountInString(o.Value) > maxLabel || utf8.RuneCountInString(o.Label) > maxLabel {
				return bad("an option may have at most %d characters", maxLabel)
			}
			seen[o.Value] = true
		}
	case ControlButton:
	case ControlForm:
		if err := ValidateFields(c.Fields); err != nil {
			return bad("%s", err)
		}
	default:
		return bad("unknown control")
	}
	if needs != KindAuto {
		if d.Kind != KindAuto && d.Kind != needs {
			return bad("this control does not fit the kind of the point")
		}
		d.Kind = needs
	}
	if utf8.RuneCountInString(c.Label) > maxLabel {
		return bad("a name may have at most %d characters", maxLabel)
	}
	if c.Timeout < 0 || c.Timeout > maxTimeout {
		return bad("the time for the confirmation must be between 0 and %d seconds", maxTimeout)
	}
	switch c.Guard {
	case GuardNone, GuardConfirm, GuardHold:
	default:
		return bad("unknown guard")
	}
	return nil
}

// CommandStatus is what became of a command.
type CommandStatus string

// The states of a command. Only CommandPending is not final, except that a
// late report still turns CommandUnconfirmed into CommandConfirmed.
const (
	// CommandPending waits for the device to report the new value.
	CommandPending CommandStatus = "pending"
	// CommandConfirmed means that the device reported it.
	CommandConfirmed CommandStatus = "confirmed"
	// CommandUnconfirmed means that no report came in time.
	CommandUnconfirmed CommandStatus = "unconfirmed"
	// CommandSent is final for a point without feedback: a flow took the
	// command, nothing more is known.
	CommandSent CommandStatus = "sent"
	// CommandReplaced means that another command came before the report.
	// Only the log has it: a point shows its last command.
	CommandReplaced CommandStatus = "replaced"
)

// CommandStatuses are all states, for the generated wire types.
var CommandStatuses = []string{string(CommandPending), string(CommandConfirmed), string(CommandUnconfirmed), string(CommandSent), string(CommandReplaced)}

// Command is the last command of a point: what somebody wants it to be.
type Command struct {
	ID uint64
	// Value is a bool, float64 or string; true for a button. What somebody
	// filled into a form goes to the flow only, not to every dashboard and
	// the log: here it is true.
	Value  any
	User   string
	At     time.Time
	Status CommandStatus
	// taken says that a flow took it; only then it is logged.
	taken bool
	// form is what was filled in, as JSON, to recognize the same command.
	form string
}
