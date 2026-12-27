// Package nodered converts between Node-RED's flows.json export (a flat
// array of nodes with "wires") and Go-RED flows, so flows built in
// Node-RED can be brought over and Go-RED flows can be handed back.
//
// Node-RED node types that Go-RED implements under the same name are
// mapped property by property (see convertConfig / exportConfig). Nodes of
// other types are kept with their type and raw properties, and reported
// as warnings: they show up on the canvas and fail at deploy with a
// readable message, which beats silently dropping them.
package nodered

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Raw is one element of a Node-RED export.
type Raw = map[string]interface{}

// ImportResult is what Import produced: one flow per Node-RED tab, the
// subflows of the export (under their Node-RED IDs, which the caller
// replaces), plus warnings about what could not be carried over
// exactly.
type ImportResult struct {
	Flows    []*engine.Flow
	Subflows []*engine.Subflow
	// Shared are the config nodes of no tab, which every flow can use.
	Shared   map[string]*engine.Node
	Warnings []string
	// Stopped holds the IDs of disabled tabs when the import ran with
	// Options.StopDisabledTabs; their nodes keep their own disabled flag.
	Stopped map[string]bool
}

// Options tune an import.
type Options struct {
	// Credentials are the decrypted flows_cred.json (DecryptCredentials).
	Credentials Credentials
	// StopDisabledTabs reads a disabled tab as a flow that does not run
	// (ImportResult.Stopped), as the admin API needs it, instead of
	// disabling each of its nodes, as an import into the editor does.
	StopDisabledTabs bool
}

// Node-RED nodes are drawn around their center; Go-RED positions are the
// top-left corner of a 140 x 36 card.
const (
	offsetX = 70
	offsetY = 15
)

// configTypes are Node-RED config nodes (no wires, shared by reference).
var configTypes = map[string]bool{
	"mqtt-broker": true, "tls-config": true, "websocket-listener": true, "websocket-client": true, "http proxy": true,
	"sqlitedb": true, "serial-port": true, "http-listener": true, "http-auth": true, "http-login": true, "http-client": true,
	"notify-channel": true, "on-call": true, "work-calendar": true,
}

// unknownConfigKey marks, in the config of a node of an unknown type, that
// it was a config node in Node-RED (no wires, no place on the canvas), so
// that it is exported as one.
const unknownConfigKey = "_configNode"

// maxUnknownOutputs bounds the outputs an export gives a node of an unknown
// type, whose count comes from its connections.
const maxUnknownOutputs = 1000

// knownType reports whether convertConfig maps typ.
func knownType(typ string) bool {
	_, known := convertConfig(typ, Raw{}, &warnings{})
	return known
}

// referenceProperties name the config properties that hold a config node id.
var referenceProperties = []string{"broker", "server", "tls", "proxy", "mydb", "serial", "login", "client"}

// endpointTypes are Node-RED types with properties only Go-RED has: who may
// call the endpoint, and where it listens. They stay in an export, where
// Node-RED ignores them, so that a flow coming back is not open to anyone.
var endpointTypes = map[string]bool{"http in": true, "websocket-listener": true}

// endpointProperties are those properties.
var endpointProperties = []string{"listener", "auth", "roles", "subjectParam", "schema", "summary", "details", "answerSchema", "hidden"}

// websocketProperties are those of "websocket in" and "websocket out" that
// only Go-RED has. Node-RED always answers the sender if there is one.
var websocketProperties = []string{"output", "to", "subject"}

// requestProperties are those of "http request" that only Go-RED has. They
// stay in an export too; "authType" is then a value Node-RED does not know,
// and it logs in nowhere.
var requestProperties = []string{"client", "login", "retries", "retryDelayMs", "retryAll", "paging", "pageNext", "pageParameter", "pageStart", "pageItems", "pageOutput", "maxPages"}

// responseProperties are those of "http response" that only Go-RED has.
var responseProperties = []string{"send", "file", "folder", "sendFirst", "saveAs", "protection", "cookies"}

// bufferProperties are those of the buffer, which nodes of Node-RED do not
// have (base.AddBuffer).
var bufferProperties = []string{"buffer", "bufferParallel", "bufferAttempts", "bufferMaxAgeMs", "bufferMessages", "bufferMB", "bufferFull"}

// IsExport reports whether data looks like a Node-RED export (a JSON array).
func IsExport(data []byte) bool {
	trimmed := strings.TrimSpace(string(data))
	return strings.HasPrefix(trimmed, "[")
}

type warnings struct {
	counts map[string]int
	order  []string
}

func (w *warnings) add(format string, args ...interface{}) {
	if w.counts == nil {
		w.counts = map[string]int{}
	}
	msg := fmt.Sprintf(format, args...)
	if _, seen := w.counts[msg]; !seen {
		w.order = append(w.order, msg)
	}
	w.counts[msg]++
}

func (w *warnings) list() []string {
	out := make([]string, 0, len(w.order))
	for _, msg := range w.order {
		if n := w.counts[msg]; n > 1 {
			out = append(out, fmt.Sprintf("%s (%d×)", msg, n))
		} else {
			out = append(out, msg)
		}
	}
	return out
}

// Import parses a Node-RED export. Every tab becomes a flow and every
// subflow definition a subflow; nodes become their nodes, "wires" become
// connections, groups become groups. Config nodes without a tab are shared by
// every flow; one of a tab goes there and into whatever else references it.
func Import(data []byte) (*ImportResult, error) {
	return ImportWithCredentials(data, nil)
}

// ImportWithCredentials is Import with the credentials Node-RED keeps apart
// in flows_cred.json (DecryptCredentials): each node gets its entry as
// "credentials", as in an export made with credentials, and they are
// mapped from there.
func ImportWithCredentials(data []byte, creds Credentials) (*ImportResult, error) {
	return ImportWithOptions(data, Options{Credentials: creds})
}

// ImportWithOptions is Import with Options.
func ImportWithOptions(data []byte, opts Options) (*ImportResult, error) {
	creds := opts.Credentials
	var raws []Raw
	if err := json.Unmarshal(data, &raws); err != nil {
		return nil, fmt.Errorf("not a Node-RED export: %w", err)
	}
	for _, raw := range raws {
		fields, ok := creds[str(raw["id"])]
		if !ok {
			continue
		}
		merged, _ := raw["credentials"].(map[string]interface{})
		if merged == nil {
			merged = map[string]interface{}{}
		}
		for k, v := range fields {
			if _, set := merged[k]; !set {
				merged[k] = v
			}
		}
		raw["credentials"] = merged
	}

	im := &importer{w: &warnings{}, configs: map[string]Raw{}, groups: map[string][]Raw{}}
	var tabs, subflowDefs []Raw
	subflowIDs := map[string]bool{}
	for _, raw := range raws {
		if str(raw["type"]) == "subflow" {
			subflowIDs[str(raw["id"])] = true
		}
	}

	byZ := map[string][]Raw{}
	var tabOrder []string
	for _, raw := range raws {
		typ := str(raw["type"])
		z := str(raw["z"])
		switch {
		case typ == "tab":
			tabs = append(tabs, raw)
		case typ == "subflow":
			subflowDefs = append(subflowDefs, raw)
		case typ == "group":
			im.groups[z] = append(im.groups[z], raw)
		case typ == "":
			im.w.add("an element without a type was skipped")
		default:
			if id, ok := engine.SubflowID(typ); ok && !subflowIDs[id] {
				im.w.add("subflow %q is used but not part of the export; its instances cannot run", id)
			}
			if _, hasWires := raw["wires"]; !hasWires || configTypes[typ] {
				if typ == "global-config" {
					if env, _ := raw["env"].([]interface{}); len(env) > 0 {
						im.w.add("the global environment variables were not imported; set them for each flow or on the server")
					}
					continue
				}
				im.configs[str(raw["id"])] = raw
				continue
			}
			if _, seen := byZ[z]; !seen && !subflowIDs[z] {
				tabOrder = append(tabOrder, z)
			}
			byZ[z] = append(byZ[z], raw)
		}
	}

	result := &ImportResult{}
	for _, def := range subflowDefs {
		id := str(def["id"])
		result.Subflows = append(result.Subflows, im.subflow(def, byZ[id]))
	}

	seenTabs := map[string]bool{}
	build := func(id, name, info string, disabled bool, nodes []Raw) {
		flow := engine.NewFlow(id, name)
		flow.Description = info
		if disabled && opts.StopDisabledTabs {
			if result.Stopped == nil {
				result.Stopped = map[string]bool{}
			}
			result.Stopped[id] = true
			disabled = false
		}
		flow.Nodes, flow.Connections = im.container(id, nodes, disabled)
		flow.Groups = im.convertGroups(im.groups[id], flow.Nodes)
		result.Flows = append(result.Flows, flow)
	}
	for _, tab := range tabs {
		id := str(tab["id"])
		seenTabs[id] = true
		build(id, firstNonEmpty(str(tab["label"]), str(tab["name"]), "Imported flow"), str(tab["info"]), boolean(tab["disabled"]), byZ[id])
	}
	for _, z := range tabOrder {
		if !seenTabs[z] {
			build(firstNonEmpty(z, "imported"), "Imported flow", "", false, byZ[z])
		}
	}
	result.Shared = map[string]*engine.Node{}
	for _, id := range sortedKeys(im.configs) {
		if im.isShared(id) {
			result.Shared[id] = convertNode(im.configs[id], im.w)
		}
	}

	qualifyLinks(result, im.w)
	result.Warnings = im.w.list()
	return result, nil
}

// importer holds what Import collects before it builds flows and
// subflows: config nodes (by ID) and groups (by the tab or subflow they
// are on).
type importer struct {
	w       *warnings
	configs map[string]Raw
	groups  map[string][]Raw
}

// isShared reports whether id is a config node of no tab and no subflow.
func (im *importer) isShared(id string) bool {
	cfg, ok := im.configs[id]
	return ok && str(cfg["z"]) == ""
}

// container converts the nodes of the tab or subflow z, their wires, its
// config nodes and those of others that they reference.
func (im *importer) container(z string, raws []Raw, disabled bool) (map[string]*engine.Node, []engine.NodeConnection) {
	nodes := map[string]*engine.Node{}
	refs := map[string]bool{}
	for _, raw := range raws {
		node := convertNode(raw, im.w)
		if disabled {
			node.Disabled = true
		}
		nodes[node.ID] = node
		for _, prop := range referenceProperties {
			if prop == "server" && sameProperties[node.Type] {
				continue // the e-mail nodes' "server" is a host name
			}
			if ref, ok := node.Config[prop].(string); ok && ref != "" {
				refs[ref] = true
			}
		}
		if !knownType(node.Type) || endpointTypes[node.Type] {
			im.unknownRefs(node.Config, refs)
		}
	}
	conns := []engine.NodeConnection{}
	for _, raw := range raws {
		conns = append(conns, convertWires(raw, nodes, im.w)...)
	}
	for ref := range refs {
		cfg, ok := im.configs[ref]
		if !ok {
			im.w.add("config node %q is referenced but not part of the export", ref)
			continue
		}
		im.addConfig(cfg, nodes)
	}
	for _, id := range sortedKeys(im.configs) {
		if z != "" && str(im.configs[id]["z"]) == z {
			im.addConfig(im.configs[id], nodes)
		}
	}
	return nodes, conns
}

// addConfig adds a config node to nodes and, for a type Go-RED does not
// know, the config nodes it refers to in turn (a dashboard group its tab).
func (im *importer) addConfig(cfg Raw, nodes map[string]*engine.Node) {
	id := str(cfg["id"])
	if _, exists := nodes[id]; exists || im.isShared(id) {
		return
	}
	node := convertNode(cfg, im.w)
	nodes[id] = node
	if knownType(node.Type) && !endpointTypes[node.Type] {
		return
	}
	refs := map[string]bool{}
	im.unknownRefs(node.Config, refs)
	for ref := range refs {
		im.addConfig(im.configs[ref], nodes)
	}
}

// unknownRefs adds the config nodes that an unknown type's properties name
// to refs. Which properties are references is not known, so every text that
// is the ID of a config node in the export counts.
func (im *importer) unknownRefs(config map[string]interface{}, refs map[string]bool) {
	for _, v := range config {
		im.collectRefs(v, refs)
	}
}

// collectRefs looks for the IDs of config nodes also in lists, such as the
// steps of "escalate".
func (im *importer) collectRefs(v interface{}, refs map[string]bool) {
	switch v := v.(type) {
	case string:
		if im.configs[v] != nil {
			refs[v] = true
		}
	case []interface{}:
		for _, element := range v {
			im.collectRefs(element, refs)
		}
	case map[string]interface{}:
		im.unknownRefs(v, refs)
	}
}

// Export renders a flow as a Node-RED export: the shared config nodes and the
// definitions of the subflows it uses (each followed by its nodes and
// groups), then a tab element followed by the flow's groups and nodes with
// "wires". subflows and shared must hold everything the flow uses, also
// through others.
func Export(flow *engine.Flow, subflows []*engine.Subflow, shared []*engine.Node) []Raw {
	return ExportAll([]*engine.Flow{flow}, subflows, shared, nil)
}

// isConfig reports whether node is a config node in Node-RED.
func isConfig(node *engine.Node) bool {
	return configTypes[node.Type] || boolean(node.Config[unknownConfigKey])
}

// exportNodes renders the nodes of a tab or subflow z.
func exportNodes(z string, nodes map[string]*engine.Node, conns []engine.NodeConnection, groups map[string]*engine.Group, outputs map[string]int) []Raw {
	groupOf := map[string]string{}
	for id, g := range groups {
		for _, m := range g.Nodes {
			groupOf[m] = id
		}
	}
	var out []Raw
	for _, id := range sortedNodeIDsOf(nodes) {
		node := nodes[id]
		raw := Raw{
			"id":   node.ID,
			"type": node.Type,
			"name": node.Name,
		}
		for k, v := range exportConfig(node.Type, node.Config) {
			raw[k] = v
		}
		if node.Type == "e-mail" {
			raw["dname"] = node.Name
		}
		if z != "" {
			raw["z"] = z
		}
		if node.Disabled {
			raw["d"] = true
		}
		if !isConfig(node) {
			raw["x"] = node.X + offsetX
			raw["y"] = node.Y + offsetY
			raw["wires"] = wiresOf(node, conns, outputs)
			if g, ok := groupOf[id]; ok {
				raw["g"] = g
			}
		}
		out = append(out, raw)
	}
	return out
}

// convertNode maps one Node-RED node to an engine node.
func convertNode(raw Raw, w *warnings) *engine.Node {
	typ := str(raw["type"])
	node := &engine.Node{
		ID:       str(raw["id"]),
		Type:     typ,
		Name:     str(raw["name"]),
		X:        math.Max(0, num(raw["x"])-offsetX),
		Y:        math.Max(0, num(raw["y"])-offsetY),
		Disabled: boolean(raw["d"]),
	}
	if typ == "comment" && node.Name == "" {
		node.Name = "Comment"
	}
	if typ == "e-mail" {
		node.Name = str(raw["dname"]) // "name" is the recipient there
	}
	config, known := convertConfig(typ, raw, w)
	if properties, registered := extensionProperties(typ); !known && !registered {
		w.add("node type %q is not available in Go-RED; the node was kept and drops its messages", typ)
	} else if builtinNames[typ] && foreign(raw, properties) {
		w.add("node %q: Go-RED has its own node type %q with other settings; check what it does here", firstNonEmpty(node.Name, node.ID), typ)
	}
	if _, hasWires := raw["wires"]; !known && !hasWires {
		config[unknownConfigKey] = true
	}
	node.Config = config
	if info := str(raw["info"]); info != "" && typ != "comment" {
		node.Description = info
	}
	return node
}

// builtinNames are types of Go-RED's own whose names packages for Node-RED
// use for something else.
var builtinNames = map[string]bool{"aggregate": true, "alarm": true, "counter": true, "deduplicate": true, "escalate": true, "health": true, "instance": true, "kafka in": true, "kafka out": true, "oee": true, "queue": true, "retry": true, "s3": true, "s3 in": true, "scheduler": true, "sftp": true, "sftp in": true, "shift": true, "state machine": true, "unit": true, "validate": true, "watchdog": true}

// foreign reports whether a node has settings but none that its type has
// here.
func foreign(raw Raw, properties map[string]registry.Property) bool {
	settings := false
	for key := range raw {
		if structuralKeys[key] {
			continue
		}
		if _, ok := properties[key]; ok {
			return false
		}
		settings = true
	}
	return settings
}

// convertWires turns a node's "wires" into connections.
func convertWires(raw Raw, nodes map[string]*engine.Node, w *warnings) []engine.NodeConnection {
	wires, _ := raw["wires"].([]interface{})
	source := str(raw["id"])
	typ := str(raw["type"])
	var out []engine.NodeConnection
	for index, targetsRaw := range wires {
		targets, _ := targetsRaw.([]interface{})
		if len(targets) == 0 {
			continue
		}
		port := outputPort(typ, index)
		if port == "" {
			w.add("node type %q has one output in Go-RED; wires from output %d were dropped", typ, index+1)
			continue
		}
		for _, targetRaw := range targets {
			target := str(targetRaw)
			if _, ok := nodes[target]; !ok {
				w.add("a wire to node %q outside its tab was dropped", target)
				continue
			}
			out = append(out, engine.NodeConnection{
				ID:         fmt.Sprintf("%s-%d-%s", source, index, target),
				SourceNode: source,
				SourcePort: port,
				TargetNode: target,
				TargetPort: "input",
			})
		}
	}
	return out
}

// outputPort is the Go-RED port id for Node-RED output index i, or "" when
// the Go-RED node has no such output.
func outputPort(nodeType string, index int) string {
	if numberedPorts(nodeType) {
		return strconv.Itoa(index)
	}
	if ports := namedPorts(nodeType); index < len(ports) {
		return ports[index]
	}
	if index == 0 {
		return "output"
	}
	if !knownType(nodeType) {
		return strconv.Itoa(index) // how many outputs it has is not known
	}
	return ""
}

// numberedPorts reports whether a node type's output ports are "0", "1",
// ... (switch, function, subflow instances).
func numberedPorts(nodeType string) bool {
	_, instance := engine.SubflowID(nodeType)
	return instance || nodeType == "switch" || nodeType == "function"
}

// namedPorts are the output ports of a node type that has several with names
// of their own (ask, queue), nil for any other.
func namedPorts(nodeType string) []string {
	meta, err := registry.GetGlobalRegistry().GetMetadata(nodeType)
	if err != nil || meta.OutputsFrom != nil || len(meta.Outputs) < 2 || numberedPorts(nodeType) {
		return nil
	}
	ports := make([]string, len(meta.Outputs))
	for i, port := range meta.Outputs {
		ports[i] = port.ID
	}
	return ports
}

// portNumber is the inverse of outputPort; -1 for a port that is not there.
func portNumber(nodeType, port string) int {
	if named := namedPorts(nodeType); named != nil {
		return slices.Index(named, port)
	}
	if numberedPorts(nodeType) || !knownType(nodeType) {
		index, _ := strconv.Atoi(port)
		return index
	}
	return 0
}

// wiresOf renders a node's outgoing connections as Node-RED wires.
// subflowOutputs gives the output count of every exported subflow type.
// Connections to a subflow's output ($out) are not wires.
func wiresOf(node *engine.Node, conns []engine.NodeConnection, subflowOutputs map[string]int) [][]string {
	outputs := 1
	if n, ok := subflowOutputs[node.Type]; ok {
		outputs = n
	}
	switch node.Type {
	case "switch":
		if rules, ok := node.Config["rules"].([]interface{}); ok {
			outputs = len(rules)
		} else {
			outputs = 0
		}
	case "function":
		outputs = 1
		if n, ok := node.Config["outputs"].(float64); ok && n >= 0 {
			outputs = int(n)
		}
	case "comment", "link out", "tcp out", "udp out":
		if node.Type == "comment" || node.Type == "link out" {
			outputs = 0
		}
	}
	outputs = max(outputs, len(namedPorts(node.Type)))
	if !knownType(node.Type) {
		for _, conn := range conns {
			if n, err := strconv.Atoi(conn.SourcePort); err == nil && conn.SourceNode == node.ID && n >= outputs && n < maxUnknownOutputs {
				outputs = n + 1
			}
		}
	}
	wires := make([][]string, outputs)
	for i := range wires {
		wires[i] = []string{}
	}
	for _, conn := range conns {
		if conn.SourceNode != node.ID || conn.TargetNode == engine.SubflowOutputNode {
			continue
		}
		index := portNumber(node.Type, conn.SourcePort)
		if index < 0 || index >= len(wires) {
			continue
		}
		wires[index] = append(wires[index], conn.TargetNode)
	}
	return wires
}

// ---------------------------------------------------------------- helpers

func str(v interface{}) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		if x == math.Trunc(x) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case nil:
		return ""
	default:
		return fmt.Sprint(x)
	}
}

func num(v interface{}) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			return 0
		}
		return f
	default:
		return 0
	}
}

func boolean(v interface{}) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x == "true"
	default:
		return false
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func sortedKeys(m map[string]Raw) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedNodeIDsOf(nodes map[string]*engine.Node) []string {
	ids := make([]string, 0, len(nodes))
	for id := range nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func typed(vt, v string) map[string]interface{} {
	if vt == "" {
		vt = "str"
	}
	return map[string]interface{}{"type": vt, "value": v}
}

func ref(pt, path string) map[string]interface{} {
	if pt == "" {
		pt = "msg"
	}
	return map[string]interface{}{"type": pt, "path": path}
}

func typedOf(v interface{}) (string, string) {
	m, _ := v.(map[string]interface{})
	if _, ok := m["value"]; !ok {
		// The editor stores msg, flow and global values with their path.
		return str(m["type"]), str(m["path"])
	}
	return str(m["type"]), str(m["value"])
}

func refOf(v interface{}) (string, string) {
	m, _ := v.(map[string]interface{})
	return str(m["type"]), str(m["path"])
}

func stringList(v interface{}) []string {
	items, _ := v.([]interface{})
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s := str(item); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func toInterfaces(items []string) []interface{} {
	out := make([]interface{}, len(items))
	for i, s := range items {
		out[i] = s
	}
	return out
}
