// Package base holds the small helpers node packages share instead of
// hand-rolling them: reading JSON-decoded configuration maps with defaults
// (Config, Decode), coercing message values (ToFloat, ToString, ToBytes,
// ...), parsing typedvalue.Value and PropertyRef from their config-map form
// (ParseValue, ParsePropertyRef), and reaching the registry.NodeRuntime in a
// Receive or Start context (Runtime, Resolvers).
//
// It is deliberately not a framework: a node implements the registry
// interfaces itself and calls these functions where it needs them. Nothing
// here changes the shape of a node's configuration or its metadata.
package base
