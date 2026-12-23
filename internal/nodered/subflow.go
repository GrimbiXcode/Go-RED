package nodered

import (
	"fmt"
	"sort"
	"strconv"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
)

// Subflows, subflow instances and groups. Node-RED keeps a subflow's
// input and output wiring on the subflow element ("in" and "out", each a
// list of ports with "wires": [{id, port}]); Go-RED keeps it as
// connections from engine.SubflowInputNode and to engine.SubflowOutputNode.

// envTypes are the environment variable types Go-RED evaluates; others are
// imported as strings with a warning.
var envTypes = map[string]bool{"str": true, "num": true, "bool": true, "json": true, "env": true}

// subflow converts a Node-RED subflow definition and the nodes on it.
func (im *importer) subflow(def Raw, inner []Raw) *engine.Subflow {
	id := str(def["id"])
	sf := &engine.Subflow{
		ID:          id,
		Name:        firstNonEmpty(str(def["name"]), id),
		Description: str(def["info"]),
		Category:    str(def["category"]),
		Color:       str(def["color"]),
		Icon:        str(def["icon"]),
		Env:         convertEnv(def["env"], im.w),
		Inputs:      []engine.SubflowPort{},
		Outputs:     []engine.SubflowPort{},
	}
	sf.Nodes, sf.Connections = im.container(sf.ID, inner, false)
	sf.Groups = im.convertGroups(im.groups[id], sf.Nodes)

	ins, _ := def["in"].([]interface{})
	for i, in := range ins {
		port, _ := in.(map[string]interface{})
		if i > 0 {
			im.w.add("subflow %q: only one input is supported; further inputs were dropped", sf.Name)
			break
		}
		sf.Inputs = append(sf.Inputs, engine.SubflowPort{X: num(port["x"]), Y: num(port["y"])})
		for _, target := range portWires(port) {
			if _, ok := sf.Nodes[target.id]; !ok {
				continue
			}
			sf.Connections = append(sf.Connections, engine.NodeConnection{
				ID: fmt.Sprintf("%s-in-%s", id, target.id), SourceNode: engine.SubflowInputNode,
				TargetNode: target.id, TargetPort: "input",
			})
		}
	}

	outs, _ := def["out"].([]interface{})
	for k, out := range outs {
		port, _ := out.(map[string]interface{})
		sf.Outputs = append(sf.Outputs, engine.SubflowPort{X: num(port["x"]), Y: num(port["y"])})
		for _, source := range portWires(port) {
			conn := engine.NodeConnection{
				ID:         fmt.Sprintf("%s-%s-%d-out-%d", id, source.id, source.port, k),
				TargetNode: engine.SubflowOutputNode,
				TargetPort: strconv.Itoa(k),
			}
			switch node, ok := sf.Nodes[source.id]; {
			case source.id == id:
				conn.SourceNode = engine.SubflowInputNode
			case ok:
				conn.SourceNode, conn.SourcePort = source.id, outputPort(node.Type, source.port)
				if conn.SourcePort == "" {
					im.w.add("node type %q has one output in Go-RED; wires from output %d were dropped", node.Type, source.port+1)
					continue
				}
			default:
				continue
			}
			sf.Connections = append(sf.Connections, conn)
		}
	}
	if labels, ok := def["outputLabels"].([]interface{}); ok {
		for k := range sf.Outputs {
			if k < len(labels) {
				sf.Outputs[k].Label = str(labels[k])
			}
		}
	}
	if status, ok := def["status"].(map[string]interface{}); ok && len(portWires(status)) > 0 {
		im.w.add("subflow %q: the status output is not supported and was dropped", sf.Name)
	}
	return sf
}

type portWire struct {
	id   string
	port int
}

// portWires reads the "wires" of a subflow port: [{id, port}].
func portWires(port map[string]interface{}) []portWire {
	wires, _ := port["wires"].([]interface{})
	out := make([]portWire, 0, len(wires))
	for _, w := range wires {
		m, _ := w.(map[string]interface{})
		if id := str(m["id"]); id != "" {
			out = append(out, portWire{id: id, port: int(num(m["port"]))})
		}
	}
	return out
}

// convertGroups converts the groups of one tab or subflow. Members that
// are not nodes or groups of the same container are dropped.
func (im *importer) convertGroups(raws []Raw, nodes map[string]*engine.Node) map[string]*engine.Group {
	if len(raws) == 0 {
		return nil
	}
	ids := map[string]bool{}
	for _, raw := range raws {
		ids[str(raw["id"])] = true
	}
	out := make(map[string]*engine.Group, len(raws))
	owner := map[string]string{}
	for _, raw := range raws {
		id := str(raw["id"])
		g := &engine.Group{
			ID:    id,
			Name:  str(raw["name"]),
			Nodes: []string{},
			Env:   convertEnv(raw["env"], im.w),
			X:     num(raw["x"]),
			Y:     num(raw["y"]),
			W:     num(raw["w"]),
			H:     num(raw["h"]),
		}
		if style, ok := raw["style"].(map[string]interface{}); ok {
			g.Style = style
		}
		for _, m := range stringList(raw["nodes"]) {
			_, isNode := nodes[m]
			if (!isNode && !ids[m]) || m == id || owner[m] != "" {
				im.w.add("group %q: a member that is not on the same tab was dropped", firstNonEmpty(g.Name, id))
				continue
			}
			owner[m] = id
			g.Nodes = append(g.Nodes, m)
		}
		out[id] = g
	}
	return out
}

// convertEnv converts a Node-RED env list ([{name, type, value}]).
func convertEnv(v interface{}, w *warnings) []engine.EnvVar {
	items, _ := v.([]interface{})
	if len(items) == 0 {
		return nil
	}
	out := make([]engine.EnvVar, 0, len(items))
	for _, item := range items {
		m, _ := item.(map[string]interface{})
		name := str(m["name"])
		if name == "" {
			continue
		}
		typ := firstNonEmpty(str(m["type"]), "str")
		if !envTypes[typ] {
			w.add("environment variable %q: type %q is not supported and was imported as a string", name, typ)
			typ = "str"
		}
		out = append(out, engine.EnvVar{Name: name, Type: typ, Value: str(m["value"])})
	}
	return out
}

// envConfig renders env variables as a node config value (a subflow
// instance's "env").
func envConfig(vars []engine.EnvVar) []interface{} {
	out := make([]interface{}, len(vars))
	for i, v := range vars {
		out[i] = map[string]interface{}{"name": v.Name, "type": firstNonEmpty(v.Type, "str"), "value": v.Value}
	}
	return out
}

func exportEnv(vars []engine.EnvVar) []interface{} {
	if vars == nil {
		return []interface{}{}
	}
	return envConfig(vars)
}

// exportSubflow renders a subflow definition with its input and output
// wiring.
func exportSubflow(sf *engine.Subflow) Raw {
	in := make([]interface{}, len(sf.Inputs))
	for i, p := range sf.Inputs {
		in[i] = map[string]interface{}{"x": p.X, "y": p.Y, "wires": []interface{}{}}
	}
	out := make([]interface{}, len(sf.Outputs))
	labels := make([]interface{}, len(sf.Outputs))
	for k, p := range sf.Outputs {
		out[k] = map[string]interface{}{"x": p.X, "y": p.Y, "wires": []interface{}{}}
		labels[k] = p.Label
	}
	for _, c := range sf.Connections {
		switch {
		case c.SourceNode == engine.SubflowInputNode && c.TargetNode != engine.SubflowOutputNode && len(in) > 0:
			port := in[0].(map[string]interface{})
			port["wires"] = append(port["wires"].([]interface{}), map[string]interface{}{"id": c.TargetNode})
		case c.TargetNode == engine.SubflowOutputNode:
			k, err := strconv.Atoi(c.TargetPort)
			if err != nil || k < 0 || k >= len(out) {
				continue
			}
			source, index := c.SourceNode, 0
			if source == engine.SubflowInputNode {
				source = sf.ID
			} else if node, ok := sf.Nodes[source]; ok {
				if index = portNumber(node.Type, c.SourcePort); index < 0 {
					continue
				}
			}
			port := out[k].(map[string]interface{})
			port["wires"] = append(port["wires"].([]interface{}), map[string]interface{}{"id": source, "port": index})
		}
	}
	raw := Raw{
		"id":           sf.ID,
		"type":         "subflow",
		"name":         sf.Name,
		"info":         sf.Description,
		"category":     sf.Category,
		"in":           in,
		"out":          out,
		"env":          exportEnv(sf.Env),
		"outputLabels": labels,
	}
	if sf.Color != "" {
		raw["color"] = sf.Color
	}
	if sf.Icon != "" {
		raw["icon"] = sf.Icon
	}
	return raw
}

// exportGroups renders the groups of tab or subflow z.
func exportGroups(z string, groups map[string]*engine.Group) []Raw {
	ids := make([]string, 0, len(groups))
	for id := range groups {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	parent := map[string]string{}
	for id, g := range groups {
		for _, m := range g.Nodes {
			parent[m] = id
		}
	}
	out := make([]Raw, 0, len(ids))
	for _, id := range ids {
		g := groups[id]
		raw := Raw{
			"id": id, "type": "group", "z": z, "name": g.Name,
			"style": g.Style, "nodes": toInterfaces(g.Nodes), "env": exportEnv(g.Env),
			"x": g.X, "y": g.Y, "w": g.W, "h": g.H,
		}
		if raw["style"] == nil {
			raw["style"] = map[string]interface{}{}
		}
		if p, ok := parent[id]; ok {
			raw["g"] = p
		}
		out = append(out, raw)
	}
	return out
}
