package nodered

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	_ "github.com/GrimbiXcode/Go-RED/internal/packs"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// converted imports one node of Node-RED and checks that it accepts what
// comes out.
func converted(t *testing.T, raw Raw) (map[string]any, []string) {
	t.Helper()
	w := &warnings{}
	typ := str(raw["type"])
	c, ok := convertConfig(typ, raw, w)
	require.True(t, ok)
	_, err := registry.GetGlobalRegistry().InitializeNode(typ, c)
	assert.NoError(t, err, "%v", c)
	return c, w.list()
}

func TestImportOfNodesThatWaitAndCollect(t *testing.T) {
	msg := func(path string) map[string]any { return ref("msg", path) }
	for i, tt := range []struct {
		raw  string
		want map[string]any
		warn string
	}{
		{`{"type":"trigger","op1":"1","op1type":"str","op2":"0","op2type":"str","duration":"250","extend":false,"units":"ms"}`,
			map[string]any{"mode": "ignore", "delayMs": 250.0, "firstPayload": typed("str", "1"), "secondPayload": typed("str", "0"), "separateTopics": false}, ""},
		{`{"type":"trigger","op1":"true","op1type":"val","op2":"","op2type":"payl","duration":"2","extend":true,"units":"min","reset":"off","bytopic":"topic","topic":"topic"}`,
			map[string]any{"mode": "extend", "delayMs": 120000.0, "firstPayload": typed("bool", "true"), "secondFrom": "latest", "resetPayload": "off", "separateTopics": true}, ""},
		{`{"type":"trigger","op1":"","op1type":"nul","op2":"0","op2type":"date","duration":"-5","units":"s"}`,
			map[string]any{"mode": "repeat", "delayMs": 5000.0, "firstPayload": map[string]any{}, "secondPayload": typed("date", "")}, ""},
		{`{"type":"trigger","op1type":"pay","op2type":"nul","duration":"0","bytopic":"topic","topic":"machine","overrideDelay":true,"outputs":2}`,
			map[string]any{"mode": "ignore", "delayMs": 0.0, "separateTopics": true}, "not by msg.machine|msg.delay|one output"},
		{`{"type":"rbe","func":"rbei","gap":"","inout":"out","septopics":true,"property":"payload","topi":"topic"}`,
			map[string]any{"mode": "rbe", "skipFirst": true, "compareWith": "passed", "separateTopics": true}, ""},
		{`{"type":"rbe","func":"deadbandEq","gap":"5%","inout":"in","septopics":false,"property":"payload.v","start":"3"}`,
			map[string]any{"mode": "deadband", "exclusive": false, "gap": 5.0, "gapUnit": "percent", "compareWith": "last", "property": msg("payload.v")}, "start value"},
		{`{"type":"rbe","func":"narrowbandEq","gap":"2","topi":"id"}`,
			map[string]any{"mode": "narrowband", "exclusive": true, "gapUnit": "value"}, "not by msg.id"},
		{`{"type":"join","mode":"custom","build":"object","property":"payload","propertyType":"msg","key":"topic","joiner":"\\n","joinerType":"str","accumulate":true,"timeout":"1.5","count":"3"}`,
			map[string]any{"mode": "custom", "build": "object", "count": 3.0, "timeoutMs": 1500.0, "accumulate": true, "useParts": true, "onTimeout": "send", "key": msg("topic"), "separator": `\n`}, ""},
		{`{"type":"join","mode":"custom","build":"buffer","propertyType":"msg","joiner":"[3,10]","joinerType":"bin","useparts":false}`,
			map[string]any{"build": "buffer", "separator": `\x03\n`, "useParts": false}, ""},
		{`{"type":"join","mode":"custom","build":"array","property":"","propertyType":"full","count":"2"}`,
			map[string]any{"build": "array", "whole": true, "property": msg("payload")}, ""},
		{`{"type":"catch","scope":null,"uncaught":true}`, map[string]any{"uncaught": true, "scope": []any{}}, ""},
		{`{"type":"tcp in","server":"server","port":"9000","datamode":"stream","datatype":"utf8","newline":"\\r\\n","trim":true}`,
			map[string]any{"server": true, "split": "delimiter", "delimiter": `\r\n`, "keepDelimiter": true, "datatype": "utf8"}, ""},
		{`{"type":"tcp in","server":"client","host":"h","port":"9000","datamode":"stream","datatype":"utf8","newline":"\\n"}`, map[string]any{"server": false, "split": "line"}, ""},
		{`{"type":"tcp in","server":"server","port":"9000","datamode":"single","datatype":"buffer","newline":""}`, map[string]any{"split": "whole"}, ""},
		{`{"type":"tcp out","host":"h","port":"1","beserver":"client","end":false}`, map[string]any{"mode": "client", "keepOpen": true}, ""},
		{`{"type":"tcp out","host":"","port":"","beserver":"reply","end":true}`, map[string]any{"mode": "reply", "closeAfter": true}, "msg._session"},
		{`{"type":"tcp out","host":"","port":"4000","beserver":"server","base64":true}`, map[string]any{"mode": "all"}, "listen on port 4000|Base64"},
		{`{"type":"tcp request","server":"h","port":"1","out":"time","ret":"string","splitc":"300"}`, map[string]any{"until": "time", "waitMs": 300.0, "datatype": "utf8"}, ""},
		{`{"type":"tcp request","server":"h","port":"1","out":"char","ret":"buffer","splitc":"0x03"}`, map[string]any{"until": "delimiter", "delimiter": `\x03`, "keepDelimiter": true, "datatype": "buffer"}, ""},
		{`{"type":"tcp request","server":"h","port":"1","out":"char","splitc":"\\n"}`, map[string]any{"until": "delimiter", "delimiter": `\n`}, ""},
		{`{"type":"tcp request","server":"h","port":"1","out":"count","splitc":"12"}`, map[string]any{"until": "length", "length": 12.0}, ""},
		{`{"type":"tcp request","server":"h","port":"1","out":"sit","ret":"string","splitc":"0","newline":"\\n"}`, map[string]any{"until": "delimiter", "keepOpen": true, "keepDelimiter": false}, "speaks unasked"},
		{`{"type":"tcp request","server":"h","port":"1","out":"immed","splitc":"0"}`, map[string]any{"until": "time"}, "always waits"},
		{`{"type":"file in","filename":"x","filenameType":"str","format":"stream"}`, map[string]any{"format": "stream"}, ""},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			var raw Raw
			require.NoError(t, json.Unmarshal([]byte(tt.raw), &raw))
			got, warned := converted(t, raw)
			for key, want := range tt.want {
				assert.Equal(t, want, got[key], key)
			}
			all := strings.Join(warned, "\n")
			if tt.warn == "" {
				assert.Empty(t, all)
				return
			}
			for _, part := range strings.Split(tt.warn, "|") {
				assert.Contains(t, all, part)
			}
		})
	}
}

// What Go-RED exports it reads again, also what Node-RED does not have.
func TestNodesThatWaitAndCollectComeBack(t *testing.T) {
	for i, tt := range []struct {
		typ    string
		config map[string]any
	}{
		{"trigger", map[string]any{"mode": "each", "delayMs": 100.0, "firstPayload": map[string]any{"type": "msg", "value": "payload"}, "secondPayload": typed("str", "x")}},
		{"trigger", map[string]any{"mode": "extend", "delayMs": 0.0, "firstPayload": map[string]any{}, "secondPayload": map[string]any{"type": "msg", "value": "payload"}, "secondFrom": "latest", "resetPayload": "r", "separateTopics": true}},
		{"trigger", map[string]any{"mode": "repeat", "delayMs": 1500.0}},
		{"rbe", map[string]any{"mode": "rbe", "skipFirst": true, "compareWith": "passed"}},
		{"rbe", map[string]any{"mode": "deadband", "exclusive": true, "gap": 1.5, "gapUnit": "value", "separateTopics": true}},
		{"rbe", map[string]any{"mode": "narrowband", "exclusive": true, "gap": 10.0, "gapUnit": "percent", "compareWith": "last"}},
		{"join", map[string]any{"mode": "custom", "build": "string", "property": ref("msg", "a.b"), "separator": `, \n`, "count": 4.0, "timeoutMs": 2000.0, "onTimeout": "error", "groupBy": ref("msg", "m"), "useParts": false}},
		{"join", map[string]any{"mode": "custom", "build": "buffer", "property": ref("msg", "payload"), "separator": `\x03\\n`, "useParts": true, "accumulate": true}},
		{"join", map[string]any{"mode": "custom", "build": "merged", "whole": true}},
		{"catch", map[string]any{"uncaught": true}},
		{"tcp in", map[string]any{"server": true, "port": 1.0, "split": "length", "length": 8.0, "datatype": "buffer"}},
		{"tcp in", map[string]any{"server": true, "port": 1.0, "split": "delimiter", "delimiter": `\x02→\r`, "keepDelimiter": true, "datatype": "buffer"}},
		{"tcp in", map[string]any{"server": true, "port": 1.0, "split": "none", "datatype": "utf8"}},
		{"tcp out", map[string]any{"mode": "client", "host": "h", "port": 1.0, "keepOpen": false}},
		{"tcp out", map[string]any{"mode": "all", "closeAfter": true}},
		{"tcp request", map[string]any{"host": "h", "port": 1.0, "until": "close", "timeoutMs": 500.0, "datatype": "utf8"}},
		{"tcp request", map[string]any{"host": "h", "port": 1.0, "until": "line", "keepOpen": true, "keepDelimiter": true}},
		{"tcp request", map[string]any{"host": "h", "port": 1.0, "until": "delimiter", "delimiter": `\r\x03`, "datatype": "buffer"}},
		{"file", map[string]any{"action": "append", "rotateMB": 10.0, "rotateDaily": true, "keep": 3.0}},
		{"file in", map[string]any{"format": "stream", "chunkSize": 100.0}},
	} {
		t.Run(fmt.Sprint(i, tt.typ), func(t *testing.T) {
			data, err := json.Marshal(exportConfig(tt.typ, tt.config))
			require.NoError(t, err)
			var raw Raw
			require.NoError(t, json.Unmarshal(data, &raw))
			raw["type"] = tt.typ
			got, _ := converted(t, raw)
			for key, want := range tt.config {
				assert.Equal(t, want, got[key], key)
			}
		})
	}

	// Exports from before a tcp request could choose waited for the end.
	c, _ := converted(t, Raw{"type": "tcp request", "server": "h", "port": "1", "tout": "0", "out": "time"})
	assert.Nil(t, c["until"])
}
