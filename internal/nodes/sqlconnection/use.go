package sqlconnection

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/tlsconfig"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/sqldb"
)

// Property is the property of a node that uses a database.
func Property(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "Database", Order: order, Widget: registry.WidgetNodeSelect, NodeTypes: []string{"sql-connection", "sqlitedb"}}
}

// AsProperty is the property of a value that says how the database gets it.
func AsProperty(order int) registry.Property {
	return registry.Property{Type: "string", Default: sqldb.AsIs, Label: "Pass as", Order: order, Widget: registry.WidgetSelect, Options: []registry.Option{
		{Value: sqldb.AsIs, Label: "It is"}, {Value: sqldb.AsTime, Label: "Date and time"}, {Value: sqldb.AsJSON, Label: "JSON"}}}
}

// Find returns the database id of a node's runtime.
func Find(ctx context.Context, id string) (sqldb.Database, *registry.NodeRuntime, error) {
	rt, ok := base.Runtime(ctx)
	if !ok {
		return nil, nil, fmt.Errorf("no runtime available")
	}
	node, found := rt.GetNode(id)
	db, ok := node.(sqldb.Database)
	if !found || !ok {
		return nil, nil, fmt.Errorf("the database %q does not exist, is disabled or could not be set up", id)
	}
	return db, rt, nil
}

// WarnTarget shows at a node that flows cannot reach the database.
func WarnTarget(ctx context.Context, db sqldb.Database) {
	if n, ok := db.(*Node); ok {
		base.WarnTarget(ctx, n.Target())
	}
}

// Short is what a node's status says about err.
func Short(err error) string {
	switch {
	case err == nil:
		return ""
	case sqldb.Refused(err):
		return "refused by the database"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case tlsconfig.Failed(err), strings.Contains(err.Error(), "TLS Handshake failed"): // SQL Server's driver hides the cause
		return "TLS failed"
	}
	var network *net.OpError
	if errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, driver.ErrBadConn) {
		return "not connected"
	}
	return "error"
}
