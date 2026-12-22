package flowmerge

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// format writes compact JSON as a project file.
func format(t testing.TB, s string) []byte {
	t.Helper()
	if s == "" {
		return nil
	}
	v, err := decode([]byte(s))
	require.NoError(t, err, s)
	out, err := encode(v)
	require.NoError(t, err)
	return out
}

func flowOf(nodes, wires, groups string) string {
	s := `{"id":"f","name":"F","nodes":{` + nodes + `},"connections":[` + wires + `]`
	if groups != "" {
		s += `,"groups":{` + groups + `}`
	}
	return s + `}`
}

func node(id, extra string) string {
	return fmt.Sprintf(`%q:{"id":%q,"type":"debug","position":{"x":1,"y":1},"config":{%s}}`, id, id, extra)
}

func wire(id, from, to string) string {
	return fmt.Sprintf(`{"id":%q,"sourceNode":%q,"targetNode":%q}`, id, from, to)
}

func group(id, extra string, members ...string) string {
	list, _ := json.Marshal(append([]string{}, members...))
	return fmt.Sprintf(`%q:{"id":%q,"nodes":%s,"x":0,"y":0,"w":9,"h":9%s}`, id, id, list, extra)
}

func boardOf(sections ...string) string {
	return `{"id":"d","name":"D","sections":[` + strings.Join(sections, ",") + `]}`
}

func section(id, name string, tiles ...string) string {
	return fmt.Sprintf(`{"id":%q,"name":%q,"tiles":[%s]}`, id, name, strings.Join(tiles, ","))
}

func tile(id, size string) string {
	return fmt.Sprintf(`{"id":%q,"point":"p","size":%q}`, id, size)
}

func pointList(points ...string) string { return `{"points":[` + strings.Join(points, ",") + `]}` }

func point(path, rest string) string { return fmt.Sprintf(`{"path":%q%s}`, path, rest) }

func subflow(ports, wires string) string {
	return `{"id":"s","name":"S","nodes":{` + node("n", "") + `},"connections":[` + wires + `],` + ports + `}`
}

type use map[string]Resolution

func TestMerge(t *testing.T) {
	abc := node("a", "") + "," + node("b", "") + "," + node("c", "")
	ab := node("a", "") + "," + node("b", "")
	num := func(s string) any { return json.Number(s) }

	tests := []struct {
		name               string
		kind               Kind
		base, ours, theirs string
		resolutions        use
		want               string
		conflicts          []Conflict
	}{
		{name: "different settings of one node", kind: Flow,
			base:   flowOf(node("a", `"x":1,"y":1`), "", ""),
			ours:   flowOf(node("a", `"x":2,"y":1`), "", ""),
			theirs: flowOf(node("a", `"x":1,"y":2,"z":0`), "", ""),
			want:   flowOf(node("a", `"x":2,"y":2,"z":0`), "", "")},
		{name: "one setting on both sides", kind: Flow,
			base:   flowOf(node("a", `"x~/":1`), "", ""),
			ours:   flowOf(node("a", `"x~/":2`), "", ""),
			theirs: flowOf(node("a", `"x~/":3`), "", ""),
			want:   flowOf(node("a", `"x~/":2`), "", ""),
			conflicts: []Conflict{{Path: "/nodes/a/config/x~0~1", Base: num("1"), Ours: num("2"),
				Theirs: num("3")}}},
		{name: "theirs", kind: Flow, resolutions: use{"/nodes/a/config/x": {Use: "theirs"}, "/no/conflict": {Use: "?"}},
			base:   flowOf(node("a", `"x":1`), "", ""),
			ours:   flowOf(node("a", `"x":2`), "", ""),
			theirs: flowOf(node("a", `"x":3`), "", ""),
			want:   flowOf(node("a", `"x":3`), "", "")},
		{name: "custom", kind: Flow, resolutions: use{"/nodes/a/config/x": {Use: "custom", Value: map[string]int{"v": 5}}},
			base:   flowOf(node("a", `"x":1`), "", ""),
			ours:   flowOf(node("a", `"x":2`), "", ""),
			theirs: flowOf(node("a", `"x":3`), "", ""),
			want:   flowOf(node("a", `"x":{"v":5}`), "", "")},
		{name: "a setting is one value", kind: Flow,
			base:   flowOf(node("a", `"x":{"type":"str","value":"a"}`), "", ""),
			ours:   flowOf(node("a", `"x":{"type":"num","value":"a"}`), "", ""),
			theirs: flowOf(node("a", `"x":{"type":"str","value":"b"}`), "", ""),
			want:   flowOf(node("a", `"x":{"type":"num","value":"a"}`), "", ""),
			conflicts: []Conflict{{Path: "/nodes/a/config/x", Base: map[string]any{"type": "str", "value": "a"},
				Ours: map[string]any{"type": "num", "value": "a"}, Theirs: map[string]any{"type": "str", "value": "b"}}}},
		{name: "numbers by value", kind: Flow,
			base:   flowOf(node("a", `"x":10,"y":0`), "", ""),
			ours:   flowOf(node("a", `"x":1e1,"y":1`), "", ""),
			theirs: flowOf(node("a", `"x":11,"y":-0.0`), "", ""),
			want:   flowOf(node("a", `"x":11,"y":1`), "", "")},
		{name: "code merges by lines", kind: Flow,
			base:   flowOf(node("a", `"func":"a\nb\nc\n"`), "", ""),
			ours:   flowOf(node("a", `"func":"A\nb\nc\n"`), "", ""),
			theirs: flowOf(node("a", `"func":"a\nb\nc\nd\n"`), "", ""),
			want:   flowOf(node("a", `"func":"A\nb\nc\nd\n"`), "", "")},
		{name: "code conflicts", kind: Flow,
			base:      flowOf(node("a", `"func":"a\nb"`), "", ""),
			ours:      flowOf(node("a", `"func":"A\nb"`), "", ""),
			theirs:    flowOf(node("a", `"func":"B"`), "", ""),
			want:      flowOf(node("a", `"func":"A\nb"`), "", ""),
			conflicts: []Conflict{{Path: "/nodes/a/config/func", Text: true, Hunks: []Hunk{{Conflict: true, Ours: "A\nb", Theirs: "B"}}, Base: "a\nb", Ours: "A\nb", Theirs: "B"}}},
		{name: "setting removed and changed", kind: Flow,
			base:      flowOf(node("a", `"x":1`), "", ""),
			ours:      flowOf(node("a", ``), "", ""),
			theirs:    flowOf(node("a", `"x":3`), "", ""),
			want:      flowOf(node("a", ``), "", ""),
			conflicts: []Conflict{{Path: "/nodes/a/config/x", Base: num("1"), Theirs: num("3")}}},
		{name: "layout and order never conflict", kind: Flow,
			base:   `{"nodes":{"a":{"position":{"x":1,"y":1}}},"order":1,"groups":{"g":{"nodes":["a"],"x":1}},"connections":[]}`,
			ours:   `{"nodes":{"a":{"position":{"x":2,"y":1}}},"order":2,"groups":{"g":{"nodes":["a"],"x":2}},"connections":[]}`,
			theirs: `{"nodes":{"a":{"position":{"x":3,"y":3}}},"order":3,"groups":{"g":{"nodes":["a"],"x":3}},"connections":[]}`,
			want:   `{"nodes":{"a":{"position":{"x":2,"y":1}}},"order":2,"groups":{"g":{"nodes":["a"],"x":2}},"connections":[]}`},
		{name: "nodes and wires of both, fresh ID", kind: Flow,
			base:   flowOf(ab, wire("w", "a", "b"), ""),
			ours:   flowOf(ab+","+node("c", ""), wire("w", "a", "b")+","+wire("x", "b", "c"), ""),
			theirs: flowOf(ab+","+node("d", ""), wire("w", "a", "b")+","+wire("x", "b", "d"), ""),
			want: flowOf(abc+","+node("d", ""),
				wire("w", "a", "b")+","+wire("x", "b", "c")+","+wire("x-2", "b", "d"), "")},
		{name: "one wire under two IDs, a named standard port", kind: Flow,
			base: flowOf(ab, "", ""),
			ours: flowOf(ab, wire("x", "a", "b"), ""),
			theirs: flowOf(ab+","+node("c", ""),
				`{"id":"y","sourceNode":"a","sourcePort":"output","targetNode":"b","targetPort":"input"}`, ""),
			want: flowOf(abc, wire("x", "a", "b"), "")},
		{name: "wire to a removed node", kind: Flow,
			base:   flowOf(ab, "", group("g", "", "a", "b")),
			ours:   flowOf(node("a", ""), "", group("g", "", "a")),
			theirs: flowOf(abc, wire("x", "a", "b")+","+wire("y", "a", "c"), group("g", "", "a", "b", "c")),
			want:   flowOf(node("a", "")+","+node("c", ""), wire("y", "a", "c"), group("g", "", "a", "c"))},
		{name: "removed and only moved", kind: Flow,
			base:   flowOf(ab, "", group("g", "", "a")),
			ours:   flowOf(node("a", ""), "", ""),
			theirs: flowOf(node("a", `"x":1`)+","+strings.Replace(node("b", ""), `"x":1`, `"x":7`, 1), "", strings.Replace(group("g", "", "a"), `"w":9`, `"w":8`, 1)),
			want:   flowOf(node("a", `"x":1`), "", "")},
		{name: "removed and changed", kind: Flow,
			base:   `{"nodes":{"a":{},"b":{"name":"b"}},"connections":[` + wire("w", "a", "b") + `],"groups":{"g":{"nodes":["b"]}}}`,
			ours:   `{"nodes":{"a":{}},"connections":[],"groups":{"g":{"nodes":[]}}}`,
			theirs: `{"nodes":{"a":{},"b":{"name":"B"}},"connections":[` + wire("w", "a", "b") + `],"groups":{"g":{"nodes":["b"]}}}`,
			want:   `{"nodes":{"a":{}},"connections":[],"groups":{"g":{"nodes":[]}}}`,
			conflicts: []Conflict{{Path: "/nodes/b", Removed: Ours, Base: map[string]any{"name": "b"},
				Theirs: map[string]any{"name": "B"}}}},
		{name: "a node that stays keeps its wires and group", kind: Flow, resolutions: use{"/nodes/b": {Use: "theirs"}},
			base:   `{"nodes":{"a":{},"b":{"name":"b"}},"connections":[` + wire("w", "a", "b") + `],"groups":{"g":{"nodes":["b"]}}}`,
			ours:   `{"nodes":{"a":{}},"connections":[],"groups":{"g":{"nodes":[]}}}`,
			theirs: `{"nodes":{"a":{},"b":{"name":"B"}},"connections":[` + wire("w", "a", "b") + `],"groups":{"g":{"nodes":["b"]}}}`,
			want:   `{"nodes":{"a":{},"b":{"name":"B"}},"connections":[` + wire("w", "a", "b") + `],"groups":{"g":{"nodes":["b"]}}}`},
		{name: "choosing the removal", kind: Flow, resolutions: use{"/nodes/b": {Use: "theirs"}},
			base:   flowOf(ab, wire("w", "a", "b"), ""),
			ours:   flowOf(node("a", "")+","+node("b", `"x":1`), wire("w", "a", "b"), ""),
			theirs: flowOf(node("a", ""), "", ""),
			want:   flowOf(node("a", ""), "", "")},
		{name: "same node added twice", kind: Flow,
			base:      flowOf("", "", ""),
			ours:      flowOf(node("a", `"x":1,"y":1`), "", ""),
			theirs:    flowOf(node("a", `"x":2,"z":1`), "", ""),
			want:      flowOf(node("a", `"x":1,"y":1,"z":1`), "", ""),
			conflicts: []Conflict{{Path: "/nodes/a/config/x", Ours: num("1"), Theirs: num("2")}}},
		{name: "a node moved to two groups", kind: Flow,
			base:   flowOf(abc, "", group("g", "", "a", "b")+","+group("h", "")+","+group("i", "")),
			ours:   flowOf(abc, "", group("g", "", "b")+","+group("h", "")+","+group("i", "", "a")),
			theirs: flowOf(abc, "", group("g", "", "b")+","+group("h", "", "a", "c")+","+group("i", "")),
			want:   flowOf(abc, "", group("g", "", "b")+","+group("h", "", "c")+","+group("i", "", "a"))},
		{name: "groups in each other", kind: Flow,
			base:   flowOf("", "", group("g", "")+","+group("h", "")),
			ours:   flowOf("", "", group("g", "", "h")+","+group("h", "")),
			theirs: flowOf("", "", group("g", "")+","+group("h", "", "g")),
			want:   flowOf("", "", group("g", "", "h")+","+group("h", ""))},
		{name: "variables", kind: Flow,
			base:   `{"nodes":{},"config":{"maxConcurrency":1,"environment":{"A":"1","B":"1"}},"groups":{"g":{"env":[{"name":"A","value":"1"}]}}}`,
			ours:   `{"nodes":{},"config":{"maxConcurrency":2,"environment":{"A":"2","B":"1"}},"groups":{"g":{"env":[{"name":"A","value":"2"}]}}}`,
			theirs: `{"nodes":{},"config":{"maxConcurrency":1,"environment":{"A":"3"}},"groups":{"g":{"env":[{"name":"N","value":"0"},{"name":"A","type":"num","value":"1"}]}}}`,
			want:   `{"nodes":{},"config":{"maxConcurrency":2,"environment":{"A":"2"}},"groups":{"g":{"nodes":[],"env":[{"name":"N","value":"0"},{"name":"A","type":"num","value":"2"}]}}}`,
			conflicts: []Conflict{{Path: "/config/environment/A", Base: "1", Ours: "2",
				Theirs: "3"}}},

		{name: "subflow variables", kind: Subflow,
			base:      subflow(`"env":[{"name":"A","value":"1"}]`, ""),
			ours:      subflow(`"env":[{"name":"A","value":"2"},{"name":"B","value":"2"}]`, ""),
			theirs:    subflow(`"env":[{"name":"A","value":"3"}]`, ""),
			want:      subflow(`"env":[{"name":"A","value":"2"},{"name":"B","value":"2"}]`, ""),
			conflicts: []Conflict{{Path: "/env/A/value", Base: "1", Ours: "2", Theirs: "3"}}},
		{name: "subflow ports", kind: Subflow,
			base:   subflow(`"inputs":[{"x":1,"y":1}],"outputs":[{"x":1,"y":1}]`, ""),
			ours:   subflow(`"inputs":[{"x":2,"y":1}],"outputs":[{"x":2,"y":2}]`, wire("i", "$in", "n")),
			theirs: subflow(`"inputs":[{"x":3,"y":1,"label":"l"}],"outputs":[{"x":1,"y":1},{"x":5,"y":5}]`, `{"id":"o","sourceNode":"n","targetNode":"$out","targetPort":"1"}`),
			want:   subflow(`"inputs":[{"x":2,"y":1,"label":"l"}],"outputs":[{"x":2,"y":2},{"x":5,"y":5}]`, wire("i", "$in", "n")+`,{"id":"o","sourceNode":"n","targetNode":"$out","targetPort":"1"}`)},
		{name: "wire to a removed output and input", kind: Subflow,
			base:   subflow(`"inputs":[{"x":1}],"outputs":[{"x":1},{"x":2}]`, ""),
			ours:   subflow(`"inputs":[],"outputs":[{"x":1}]`, ""),
			theirs: subflow(`"inputs":[{"x":1}],"outputs":[{"x":1},{"x":2}]`, wire("i", "$in", "n")+`,{"id":"o","sourceNode":"n","targetNode":"$out","targetPort":"1"}`),
			want:   subflow(`"inputs":[],"outputs":[{"x":1}]`, "")},

		{name: "tiles of both sides", kind: Dashboard,
			base:   boardOf(section("s", "S", tile("a", "small"), tile("b", "small"))),
			ours:   boardOf(section("s", "S2", tile("a", "small"), tile("x", "small"), tile("b", "small"))),
			theirs: boardOf(section("n", "N"), section("s", "S", tile("b", "wide"), tile("a", "small"), tile("y", "small"))),
			want:   boardOf(section("n", "N"), section("s", "S2", tile("b", "wide"), tile("a", "small"), tile("y", "small"), tile("x", "small")))},
		{name: "a tile moved and changed", kind: Dashboard,
			base:   boardOf(section("s", "S", tile("a", "small")), section("u", "U")),
			ours:   boardOf(section("s", "S"), section("u", "U", tile("a", "small"))),
			theirs: boardOf(section("s", "S", tile("a", "wide")), section("u", "U")),
			want:   boardOf(section("s", "S"), section("u", "U", tile("a", "wide")))},
		{name: "a tile moved to two places", kind: Dashboard,
			base:   boardOf(section("s", "S", tile("a", "small")), section("u", "U"), section("v", "V")),
			ours:   boardOf(section("s", "S"), section("u", "U", tile("a", "large")), section("v", "V")),
			theirs: boardOf(section("s", "S"), section("u", "U"), section("v", "V", tile("a", "wide"))),
			want:   boardOf(section("s", "S"), section("u", "U", tile("a", "large")), section("v", "V")),
			conflicts: []Conflict{{Path: "/sections/u/tiles/a/size", Base: "small", Ours: "large",
				Theirs: "wide"}}},
		{name: "section removed, its tiles saved and changed", kind: Dashboard,
			base:   boardOf(section("s", "S", tile("a", "small"), tile("b", "small")), section("u", "U")),
			ours:   boardOf(section("u", "U", tile("a", "small"))),
			theirs: boardOf(section("s", "S", tile("a", "wide"), tile("b", "small")), section("u", "U")),
			want:   boardOf(section("u", "U", tile("a", "wide")))},
		{name: "section removed, a tile in it changed", kind: Dashboard, resolutions: use{"/sections/s": {Use: "theirs"}},
			base:   boardOf(section("s", "S", tile("a", "small"), tile("b", "small")), section("u", "U")),
			ours:   boardOf(section("u", "U", tile("b", "small"))),
			theirs: boardOf(section("s", "S", tile("a", "wide"), tile("b", "small")), section("u", "U")),
			want:   boardOf(section("s", "S", tile("a", "wide")), section("u", "U", tile("b", "small")))},
		{name: "a tile moved into a removed section", kind: Dashboard, resolutions: use{"/sections/s": {Use: "ours"}},
			base:   boardOf(section("s", "S"), section("u", "U", tile("a", "small"))),
			ours:   boardOf(section("u", "U", tile("a", "small"))),
			theirs: boardOf(section("s", "S", tile("a", "wide")), section("u", "U")),
			want:   boardOf(section("u", "U", tile("a", "wide")))},
		{name: "a point or own content", kind: Dashboard, resolutions: use{"/sections/s/tiles/a/point": {Use: "ours"}},
			base:   boardOf(section("s", "S", `{"id":"a","point":"p"}`)),
			ours:   boardOf(section("s", "S", `{"id":"a","point":"q"}`)),
			theirs: boardOf(section("s", "S", `{"id":"a","point":"","custom":{"html":"x"}}`)),
			want:   boardOf(section("s", "S", `{"id":"a","point":"q"}`))},

		{name: "points", kind: Points,
			base:   pointList(point("a/b", `,"unit":"C"`), point("c", "")),
			ours:   pointList(point("a/b", `,"unit":"F"`), point("c", ""), point("e", "")),
			theirs: pointList(point("a/b", `,"unit":"K"`), point("d", "")),
			want:   pointList(point("a/b", `,"unit":"F"`), point("d", ""), point("e", "")),
			conflicts: []Conflict{{Path: "/points/a~1b/unit", Base: "C", Ours: "F",
				Theirs: "K"}}},
		{name: "a control and another kind", kind: Points,
			base:   pointList(point("a", `,"kind":"auto"`)),
			ours:   pointList(point("a", `,"kind":"number","unit":"C"`)),
			theirs: pointList(point("a", `,"kind":"auto","control":{"kind":"switch"}`)),
			want:   pointList(point("a", `,"kind":"number","unit":"C"`)),
			conflicts: []Conflict{{Path: "/points/a/control",
				Theirs: map[string]any{"kind": "switch"}}}},
		{name: "a control and another kind, theirs", kind: Points, resolutions: use{"/points/a/control": {Use: "theirs"}},
			base:   pointList(point("a", `,"kind":"auto"`)),
			ours:   pointList(point("a", `,"kind":"number","unit":"C"`)),
			theirs: pointList(point("a", `,"kind":"auto","control":{"kind":"switch"}`)),
			want:   pointList(point("a", `,"kind":"auto","unit":"C","control":{"kind":"switch"}`))},

		{name: "files added on both sides", kind: Flow,
			ours:      flowOf(node("a", ""), "", ""),
			theirs:    strings.Replace(flowOf(node("b", ""), "", ""), `"F"`, `"G"`, 1),
			want:      flowOf(ab, "", ""),
			conflicts: []Conflict{{Path: "/name", Ours: "F", Theirs: "G"}}},
		{name: "file removed, only sorted elsewhere", kind: Flow,
			base: `{"id":"f"}`, theirs: `{"id":"f","order":3}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base, ours, theirs := format(t, tt.base), format(t, tt.ours), format(t, tt.theirs)
			got, conflicts, err := Merge(tt.kind, base, ours, theirs, tt.resolutions)
			require.NoError(t, err)
			assert.Equal(t, string(format(t, tt.want)), string(got))
			assert.Equal(t, tt.conflicts, conflicts)
		})
	}
}

func TestMergeFile(t *testing.T) {
	broken := "{\n  <<<\n}\n"
	tests := []struct {
		name               string
		kind               Kind
		base, ours, theirs []byte
		resolutions        use
		want               []byte
		conflicts          []Conflict
	}{
		{name: "lines", kind: Other, base: []byte("a\nb\nc\n"), ours: []byte("a\nb\nc\nd"), theirs: []byte("A\nb\nc\n"), want: []byte("A\nb\nc\nd")},
		{name: "text conflict", kind: Other, base: []byte("a"), ours: []byte("b"), theirs: []byte("c"), want: []byte("b"),
			conflicts: []Conflict{{Base: "a", Ours: "b", Theirs: "c"}}},
		{name: "custom text", kind: Other, base: []byte("a"), ours: []byte("b"), theirs: []byte("c"), want: []byte("x"),
			resolutions: use{"": {Use: "custom", Value: "x"}}},
		{name: "binary", kind: Other, ours: []byte{0, 1}, theirs: []byte{0xff}, want: []byte{0, 1}, conflicts: []Conflict{{}}},
		{name: "removed", kind: Other, base: []byte("a\n"), theirs: []byte("c\n"),
			conflicts: []Conflict{{Text: true, Removed: Ours, Base: "a\n", Theirs: "c\n"}}},
		{name: "removed, theirs", kind: Flow, base: []byte("{}"), ours: []byte(`{"id":1}`), resolutions: use{"": {Use: "theirs"}}},
		{name: "not JSON", kind: Flow, base: []byte("{}\n"), ours: []byte("{\"id\":1}\n"), theirs: []byte(broken), want: []byte("{\"id\":1}\n"),
			conflicts: []Conflict{{Text: true, Hunks: []Hunk{{Conflict: true, Ours: "{\"id\":1}\n", Theirs: broken}}, Base: "{}\n", Ours: "{\"id\":1}\n", Theirs: broken}}},
		{name: "a broken base does not matter", kind: Flow, base: []byte(broken), ours: []byte(`{"id":1}`), theirs: []byte(`{"name":2}`),
			want: []byte("{\n  \"id\": 1,\n  \"name\": 2\n}\n")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, conflicts, err := Merge(tt.kind, tt.base, tt.ours, tt.theirs, tt.resolutions)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.conflicts, conflicts)
		})
	}
}

func TestMergeRefusesResolutions(t *testing.T) {
	base := format(t, flowOf(node("a", `"x":1`)+","+node("b", ""), "", ""))
	ours := format(t, flowOf(node("a", `"x":2`), "", ""))
	theirs := format(t, flowOf(node("a", `"x":3`)+","+node("b", `"y":1`), "", ""))
	for name, resolutions := range map[string]use{
		"unknown":           {"/nodes/a/config/x": {Use: "both"}},
		"custom for a node": {"/nodes/b": {Use: "custom", Value: map[string]any{}}},
		"not JSON":          {"/nodes/a/config/x": {Use: "custom", Value: func() {}}},
	} {
		t.Run(name, func(t *testing.T) {
			merged, conflicts, err := Merge(Flow, base, ours, theirs, resolutions)
			require.Error(t, err)
			assert.Nil(t, merged)
			assert.Nil(t, conflicts)
		})
	}
	_, _, err := Merge(Flow, base, nil, theirs, use{"": {Use: "custom", Value: "{}"}})
	assert.Error(t, err, "custom for a removed file")
	_, _, err = Merge(Other, base, ours, []byte("x"), use{"": {Use: "custom", Value: 5}})
	assert.Error(t, err, "a file is a text")
	_, _, err = Merge(Flow, base, ours, []byte("x"), use{"": {Use: "custom", Value: "x"}})
	assert.Error(t, err, "a flow is JSON")
}

func TestHostileFiles(t *testing.T) {
	files := []string{
		`null`, `[]`, `5`, `{}`, `{} {}`, `{"nodes":5}`, `{"nodes":{"a":null}}`, `{"nodes":null,"connections":null,"groups":null}`,
		`{"nodes":{"a":{"config":5,"position":"x","id":[]}},"config":[]}`, `{"nodes":{"a":{"config":null}},"config":{"environment":7}}`,
		`{"connections":[null]}`, `{"connections":{}}`, `{"connections":[{"sourceNode":1}]}`,
		`{"groups":{"g":{"nodes":[1]}}}`, `{"groups":{"g":{"nodes":["g","g"],"env":[{"name":"A"},{"name":"A"}]},"":{"nodes":["g"]}}}`,
		`{"env":[5],"inputs":7,"outputs":[null]}`, `{"env":{},"inputs":[[]],"outputs":{}}`,
		`{"sections":5}`, `{"sections":[null]}`, `{"sections":[{"id":"a"},{"id":"a"}]}`, `{"sections":[{"id":"a","tiles":[{"id":"t"},{"id":"t"}]}]}`,
		`{"sections":[{"id":"a","tiles":[{"id":"t"}]}]}`, `{"sections":[{"id":"t","tiles":[{"id":"x","custom":5}]}]}`,
		`{"points":[{"path":"a"},{"path":"a"}]}`, `{"points":[{"path":"a","control":[]}]}`, `{"points":[{"path":5}]}`,
		`{"x":1e999999999999999999}`, `{"x":1e-99999999}`,
		strings.Repeat("[", 200) + strings.Repeat("]", 200), `{"x":` + strings.Repeat("[", 200) + strings.Repeat("]", 200) + `}`,
	}
	resolutions := use{"": {Use: "theirs"}, "/nodes/a": {Use: "theirs"}, "/sections/a": {Use: "theirs"}}
	for _, kind := range []Kind{Flow, Subflow, Dashboard, Points, Other} {
		for _, b := range []string{files[3], files[7], files[14], files[21], files[24], files[len(files)-1]} {
			for _, o := range files {
				for _, x := range files {
					_, _, err := Merge(kind, []byte(b), []byte(o), []byte(x), nil)
					require.NoError(t, err)
					_, _, err = Merge(kind, []byte(b), []byte(o), []byte(x), resolutions)
					require.NoError(t, err)
				}
			}
		}
	}
}

func TestLargeFilesTakeNoTime(t *testing.T) {
	start := time.Now()
	lines := func(seed int64) []byte {
		random, out := rand.New(rand.NewSource(seed)), strings.Builder{}
		for range 300_000 {
			out.WriteString(strconv.Itoa(random.Intn(5)))
			out.WriteByte('\n')
		}
		return []byte(out.String())
	}
	_, conflicts, err := Merge(Other, lines(1), lines(2), lines(3), nil)
	require.NoError(t, err)
	assert.Len(t, conflicts, 1)

	wires := func(from string) string {
		all := make([]string, 50_000)
		for i := range all {
			all[i] = fmt.Sprintf(`{"id":"x","sourceNode":%q,"targetNode":"a","targetPort":"%d"}`, from, i)
		}
		return flowOf(node("a", "")+","+node("b", ""), strings.Join(all, ","), "")
	}
	_, _, err = Merge(Flow, nil, []byte(wires("a")), []byte(wires("b")), nil)
	require.NoError(t, err)
	assert.Less(t, time.Since(start), 30*time.Second)
}

func TestMergeLines(t *testing.T) {
	tests := []struct {
		base, ours, theirs, want string
		ok                       bool
	}{
		{"a\nb\nc\n", "x\nb\nc\n", "a\nb\nz\n", "x\nb\nz\n", true},
		{"a\nb\nc\n", "x\nb\nc\n", "a\ny\nc\n", "", false}, // neighbours
		{"a\nb\n", "a\nx\nb\n", "a\ny\nb\n", "", false},
		{"a\nb\n", "a\nx\nb\n", "a\nx\nb\n", "a\nx\nb\n", true},
		{"a\nb\nc\nd\n", "a\nX\nc\nd\n", "a\nX\nc\n", "a\nX\nc\n", true},
		{"", "a\n", "b\n", "", false},
		{"a\nb", "a\nb\nc", "x\na\nb", "x\na\nb\nc", true},
		{"a\r\nb\r\nc", "a\r\nb\r\nC", "A\r\nb\r\nc", "A\r\nb\r\nC", true},
	}
	for _, tt := range tests {
		got, ok := mergeLines(tt.base, tt.ours, tt.theirs)
		assert.Equal(t, tt.ok, ok, "%q %q %q", tt.base, tt.ours, tt.theirs)
		assert.Equal(t, tt.want, got)
	}
}

func TestTextHunks(t *testing.T) {
	base := "a\nb\nc\nd\ne\nf\n"
	assert.Equal(t, []Hunk{
		{Text: "A\nb\n"},
		{Conflict: true, Ours: "1\n", Theirs: "2\n"},
		{Text: "d\ne\nF\n"},
	}, textHunks(base, "A\nb\n1\nd\ne\nf\n", "a\nb\n2\nd\ne\nF\n"), "both sides' other changes are in it")
	assert.Equal(t, []Hunk{{Text: "a\n"}, {Conflict: true, Theirs: "b\n"}, {Text: "c\n"}}, textHunks(nil, "a\nc\n", "a\nb\nc\n"))
	assert.Nil(t, textHunks("a\n", nil, "b\n"))
}

func TestDiffRebuildsTheText(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	text := func() []int {
		out := make([]int, random.Intn(30))
		for i := range out {
			out[i] = random.Intn(4)
		}
		return out
	}
	for range 20_000 {
		a, b := text(), text()
		var got []int
		at := 0
		for _, c := range diff(a, b) {
			require.GreaterOrEqual(t, c.from, at)
			got = append(append(got, a[at:c.from]...), b[c.newFrom:c.newTo]...)
			at = c.to
		}
		got = append(got, a[at:]...)
		require.Equal(t, append([]int(nil), b...), append([]int(nil), got...))
	}
}

func TestOrder(t *testing.T) {
	tests := []struct{ base, ours, theirs, want string }{
		{"abc", "abc", "cab", "cab"},
		{"abc", "bca", "cab", "bca"},
		{"abc", "axbc", "abyc", "axbyc"},
		{"abc", "axbc", "aybc", "axybc"},
		{"abc", "abcx", "cbay", "cxbay"},
		{"ab", "xab", "yzab", "xyzab"},
		{"", "ab", "ba", "ab"},
		{"", "ab", "cd", "abcd"},
	}
	list := func(s string) []string { return strings.Split(s, "")[:len(s)] }
	for _, tt := range tests {
		got := order(list(tt.base), list(tt.ours), list(tt.theirs), func(string) bool { return true })
		assert.Equal(t, tt.want, strings.Join(got, ""), "%v", tt)
	}
}

// randomFile writes a valid file of a kind out of few IDs and values, so
// that the versions meet often.
func randomFile(t testing.TB, r *rand.Rand, kind Kind) []byte {
	pick := func(list ...any) any { return list[r.Intn(len(list))] }
	ids := func(from ...string) []string {
		return filter(from, func(string) bool { return r.Intn(3) > 0 })
	}
	env := func() any {
		out := []any{}
		for _, id := range ids("A", "B") {
			out = append(out, map[string]any{"name": id, "value": pick("1", "2")})
		}
		return out
	}
	root := map[string]any{"name": pick("a", "b"), "description": pick("a\nb\nc", "A\nb\nc", "a\nb\nC", "")}
	switch kind {
	case Flow, Subflow:
		nodes, groups, wires := map[string]any{}, map[string]any{}, []any{}
		starts, ends := []string{}, []string{}
		for _, id := range ids("a", "b", "c", "d") {
			nodes[id] = map[string]any{"id": id, "position": map[string]any{"x": r.Intn(3)}, "config": map[string]any{"x": r.Intn(3), "f": pick("a\nb\nc", "A\nb\nc", "a\nb\nC")}}
			starts, ends = append(starts, id), append(ends, id)
		}
		if kind == Subflow {
			inputs, outputs := []any{}, []any{}
			for range r.Intn(2) {
				inputs = append(inputs, map[string]any{"x": r.Intn(3)})
				starts = append(starts, "$in")
			}
			for range r.Intn(3) {
				outputs = append(outputs, map[string]any{"x": r.Intn(3), "label": pick("a", "b")})
				ends = append(ends, "$out")
			}
			root["inputs"], root["outputs"], root["env"] = inputs, outputs, env()
		}
		used := map[string]bool{}
		for i := range r.Intn(6) {
			if len(starts) == 0 || len(ends) == 0 {
				break
			}
			from, to := starts[r.Intn(len(starts))], ends[r.Intn(len(ends))]
			if !used[from+to] {
				used[from+to] = true
				wires = append(wires, map[string]any{"id": strconv.Itoa(i), "sourceNode": from, "targetNode": to, "targetPort": "0"})
			}
		}
		free := append([]string{}, ends...)
		for _, id := range ids("g", "h", "i") {
			members := []any{}
			free = filter(free, func(member string) bool {
				if member == "$out" || r.Intn(2) > 0 {
					return member != "$out"
				}
				members = append(members, member)
				return false
			})
			groups[id] = map[string]any{"id": id, "nodes": members, "x": r.Intn(3), "env": env()}
			free = append(free, id)
		}
		root["nodes"], root["groups"], root["connections"], root["order"] = nodes, groups, wires, r.Intn(3)
	case Dashboard:
		sections := []any{}
		tiles := ids("a", "b", "c", "d", "u")
		names := ids("s", "t", "v")
		if !set(tiles)["u"] {
			names = append(names, "u")
		}
		r.Shuffle(len(names), reflect.Swapper(names))
		for i, id := range names {
			list := []any{}
			tiles = filter(tiles, func(tile string) bool {
				if i < len(names)-1 && r.Intn(2) > 0 {
					return true
				}
				content := map[string]any{"id": tile, "point": pick("p", "q"), "size": pick("small", "wide")}
				if r.Intn(3) == 0 {
					content["point"], content["custom"] = "", map[string]any{"html": pick("x", "y")}
				}
				list = append(list, content)
				return false
			})
			sections = append(sections, map[string]any{"id": id, "name": pick("a", "b"), "tiles": list})
		}
		root["sections"] = sections
	case Points:
		points := []any{}
		for _, path := range ids("a", "b/c", "d", "e") {
			point := map[string]any{"path": path, "unit": pick("C", "F"), "kind": pick("auto", "number", "boolean")}
			if r.Intn(2) == 0 {
				if point["control"] = map[string]any{"kind": pick("switch", "slider")}; !controlFits(point) {
					delete(point, "control")
				}
			}
			points = append(points, point)
		}
		root = map[string]any{"points": points}
	}
	out, err := encode(root)
	require.NoError(t, err)
	return out
}

// checkValid checks what the server demands of a file.
func checkValid(t testing.TB, kind Kind, data []byte) {
	t.Helper()
	v, err := decode(data)
	require.NoError(t, err)
	root := v.(map[string]any)
	require.True(t, hasShape(kind, root), "%s", data)
	switch kind {
	case Flow, Subflow:
		nodes, _ := objects(root["nodes"])
		groups, _ := objects(root["groups"])
		inputs, _ := asList(root["inputs"])
		outputs, _ := asList(root["outputs"])
		wires, _ := asList(root["connections"])
		ids, ends := map[string]bool{}, map[wireKey]bool{}
		for _, item := range wires {
			wire := item.(map[string]any)
			key := keyOf(wire)
			require.True(t, nodes[key.source] != nil || kind == Subflow && key.source == "$in" && len(inputs) > 0, "%s", data)
			port, _ := strconv.Atoi(key.targetPort)
			require.True(t, nodes[key.target] != nil || kind == Subflow && key.target == "$out" && port < len(outputs), "%s", data)
			require.False(t, ids[text(wire["id"])] || ends[key], "%s", data)
			ids[text(wire["id"])], ends[key] = true, true
		}
		owner := map[string]string{}
		for id, group := range groups {
			members, _ := stringList(group["nodes"])
			for _, member := range members {
				require.True(t, nodes[member] != nil || groups[member] != nil, "%s", data)
				require.NotContains(t, owner, member, "%s", data)
				owner[member] = id
			}
		}
		for id := range groups {
			for steps := 0; owner[id] != ""; id = owner[id] {
				steps++
				require.LessOrEqual(t, steps, len(groups), "a cycle: %s", data)
			}
		}
	case Dashboard:
		all, _ := indexBoard(root["sections"])
		for _, tile := range all.tiles {
			require.True(t, customFits(tile.(map[string]any)), "%s", data)
		}
	case Points:
		_, points, _ := indexList(root["points"], "path")
		for _, point := range points {
			require.True(t, controlFits(point.(map[string]any)), "%s", data)
		}
	}
}

func TestMergeProperties(t *testing.T) {
	for _, kind := range []Kind{Flow, Subflow, Dashboard, Points} {
		t.Run(string(kind), func(t *testing.T) {
			r := rand.New(rand.NewSource(7))
			for range 300 {
				b, o, x := randomFile(t, r, kind), randomFile(t, r, kind), randomFile(t, r, kind)
				if r.Intn(10) == 0 {
					b = nil
				}
				for _, trivial := range [][4][]byte{{b, x, b, x}, {b, b, x, x}, {b, x, x, x}, {b, nil, b, nil}, {b, b, nil, nil}} {
					got, conflicts, err := Merge(kind, trivial[0], trivial[1], trivial[2], nil)
					require.NoError(t, err)
					require.Empty(t, conflicts)
					require.Equal(t, trivial[3], got)
				}
				merged, conflicts, err := Merge(kind, b, o, x, nil)
				require.NoError(t, err)
				checkValid(t, kind, merged)
				again, sameConflicts, err := Merge(kind, b, o, x, nil)
				require.NoError(t, err)
				require.Equal(t, merged, again)
				require.Equal(t, conflicts, sameConflicts)

				// Settling every conflict leaves none and never makes a new one.
				resolutions, ours := use{}, use{}
				for _, c := range conflicts {
					require.NotContains(t, resolutions, c.Path)
					resolutions[c.Path] = Resolution{Use: []string{"ours", "theirs"}[r.Intn(2)]}
					ours[c.Path] = Resolution{Use: "ours"}
				}
				settled, rest, err := Merge(kind, b, o, x, resolutions)
				require.NoError(t, err)
				checkValid(t, kind, settled)
				require.Empty(t, rest, "%s\n%s\n%s\n%v", b, o, x, resolutions)
				settled, _, err = Merge(kind, b, o, x, ours)
				require.NoError(t, err)
				require.Equal(t, string(merged), string(settled), "ours is what an open conflict shows")
			}
		})
	}
}

func FuzzMerge(f *testing.F) {
	kinds := []Kind{Flow, Subflow, Dashboard, Points, Other}
	r := rand.New(rand.NewSource(3))
	for i, kind := range kinds[:4] {
		for range 5 {
			f.Add(byte(i), randomFile(f, r, kind), randomFile(f, r, kind), randomFile(f, r, kind))
		}
	}
	f.Add(byte(4), []byte("a\nb\nc"), []byte("a\nc"), []byte("b\nc\n"))
	f.Fuzz(func(t *testing.T, k byte, base, ours, theirs []byte) {
		kind := kinds[int(k)%len(kinds)]
		merged, conflicts, err := Merge(kind, base, ours, theirs, nil)
		require.NoError(t, err)
		if parse(kind, ours).root != nil && parse(kind, theirs).root != nil {
			require.NotNil(t, parse(kind, merged).root, "%s", merged)
		}
		resolutions := use{}
		for _, c := range conflicts {
			resolutions[c.Path] = Resolution{Use: "theirs"}
		}
		_, rest, err := Merge(kind, base, ours, theirs, resolutions)
		require.NoError(t, err)
		require.Empty(t, rest)
	})
}
