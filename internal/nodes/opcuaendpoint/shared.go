package opcuaendpoint

import (
	"errors"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/opcua"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Reporter shows at a node how its requests go.
type Reporter struct{ reporter base.Reporter }

// Report shows ok or err at the node. It reports whether err is another one
// than last time.
func (r *Reporter) Report(rt *registry.NodeRuntime, ok string, err error) (news bool) {
	text := ""
	if err != nil {
		text = short(err)
	}
	return r.reporter.Report(rt, ok, err, text)
}

func short(err error) string {
	var untrusted *opcua.UntrustedError
	var status opcua.Status
	switch {
	case errors.As(err, &untrusted):
		return "certificate not accepted"
	case errors.Is(err, opcua.ErrNotConnected):
		return "not connected"
	case errors.Is(err, opcua.ErrUncertain):
		return "no answer"
	case errors.As(err, &status):
		return status.Name()
	case opcua.Lasting(err):
		return "cannot connect"
	}
	return "error"
}

// Quality adds what a server says about a value: msg.quality, and msg.status
// with the reason if the value is not a good one.
func Quality(msg registry.Msg, v opcua.Value) {
	msg["quality"] = v.Status.Quality()
	delete(msg, "status")
	if msg["quality"] != "good" {
		msg["status"] = v.Status.Name()
	}
}

// What nodes do with a value that the server calls bad.
const (
	BadIsError = "error"
	BadIsNull  = "null"
)

// Property is the property of a node that uses an endpoint.
func Property(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "OPC UA endpoint", Order: order, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"opcua-endpoint"}}
}

// NodeIDProperty is a property for a node ID of the endpoint, found by
// browsing for this class of node.
func NodeIDProperty(label, class string, order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: label, Order: order, Widget: registry.WidgetText, Placeholder: "ns=2;s=Line1.Speed",
		Explore: &registry.ExploreHint{Kind: class, Via: "endpoint"}}
}

// BadProperty chooses between BadIsError and BadIsNull.
func BadProperty(order int) registry.Property {
	return registry.Property{Type: "string", Default: BadIsError, Label: "Bad values", Order: order, Widget: registry.WidgetSelect, Options: []registry.Option{
		{Value: BadIsError, Label: "Report an error"}, {Value: BadIsNull, Label: "Send null"}}, Description: "Values the server itself marks as bad"}
}
