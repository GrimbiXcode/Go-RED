package influxconnection

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"

	"github.com/GrimbiXcode/Go-RED/internal/influx"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Property is the property of a node that chooses the database.
func Property(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "Database", Order: order, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"influxdb-connection"}}
}

// Find returns the database id of a node's runtime.
func Find(ctx context.Context, id string) (*Node, *registry.NodeRuntime, error) {
	rt, ok := base.Runtime(ctx)
	if !ok {
		return nil, nil, errors.New("no runtime available")
	}
	node, _ := rt.GetNode(id)
	db, ok := node.(*Node)
	if !ok {
		return nil, nil, fmt.Errorf("the database %q does not exist, is disabled or could not be set up", id)
	}
	return db, rt, nil
}

// WarnTarget shows at a node that flows cannot reach the database.
func WarnTarget(ctx context.Context, db *Node) {
	base.WarnTarget(ctx, base.URLAddress(db.client.URL.String()))
}

// Short is what a node's status says about err.
func Short(err error) string {
	var answer *influx.Error
	var network *net.OpError
	switch {
	case err == nil:
		return ""
	case influx.Refused(err):
		return "refused by the database"
	case influx.Denied(err):
		return "login refused"
	case errors.As(err, &answer):
		return "error"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case tlsconfig.Failed(err):
		return "TLS failed"
	case errors.As(err, &network), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "not connected"
	}
	return "error"
}
