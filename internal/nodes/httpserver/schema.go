package httpserver

import "github.com/GrimbiXcode/Go-RED/internal/registry"

// ListenerProperty is the config property "listener" of an endpoint node.
func ListenerProperty(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "Listener", Group: "Access", Order: order, Widget: registry.WidgetNodeSelect,
		NodeTypes: []string{"http-listener"}, Description: "Empty: the server's port, not encrypted"}
}

// AuthProperty is the config property "auth" of an endpoint node. The
// editor's canvas shows a lock for it.
func AuthProperty(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "Access profile", Group: "Access", Order: order, Widget: registry.WidgetNodeSelect,
		NodeTypes: []string{"http-auth"}, Description: "Without one the endpoint may stay closed"}
}

// RolesProperty is the config property "roles" of an endpoint node.
func RolesProperty(order int) registry.Property {
	return registry.Property{Type: "array", Default: []interface{}{}, Label: "Required roles", Placeholder: "orders:write", Group: "Access", Order: order,
		Widget: registry.WidgetStringList, Description: "The caller needs all of them"}
}

// SubjectProperty is the config property "subjectParam" of an endpoint node.
func SubjectProperty(order int) registry.Property {
	return registry.Property{Type: "string", Default: "", Label: "Caller must be", Placeholder: ":id", Group: "Access", Order: order,
		Widget: "text", Description: "Path parameter that holds the caller's name"}
}
