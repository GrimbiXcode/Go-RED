package nodered

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
)

// This file maps the nodes that collect, wait and frame: trigger, rbe
// (filter), join, tcp and file in. Settings that only Go-RED has are exported
// under their own names, which Node-RED ignores, and win on the way back.

// escapes are what Node-RED replaces in separators.
var escapes = strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\t`, "\t", `\e`, "\x1b", `\f`, "\f", `\0`, "\x00")

// separator is Node-RED's setting as one of base.Delimiter.
func separator(s string) string { return base.DelimiterText([]byte(escapes.Replace(s))) }

// exportSeparator is the reverse. Bytes that are no text are lost.
func exportSeparator(setting string) string {
	data, err := base.Delimiter(setting)
	if err != nil {
		return ""
	}
	return strings.NewReplacer("\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(string(data))
}

func isTrue(v any) bool { return boolean(v) || str(v) == "true" }

var triggerUnits = map[string]float64{"ms": 1, "s": 1000, "min": 60_000, "hr": 3_600_000}

func importTrigger(raw Raw, c map[string]any, w *warnings) {
	c["firstPayload"] = triggerPayload(str(raw["op1type"]), str(raw["op1"]), "1", w)
	c["secondPayload"] = triggerPayload(str(raw["op2type"]), str(raw["op2"]), "0", w)
	if str(raw["op2type"]) == "payl" {
		c["secondFrom"] = "latest"
	}
	duration := 250.0
	if d, err := strconv.ParseFloat(str(raw["duration"]), 64); err == nil {
		duration = d
	}
	switch {
	case duration < 0:
		c["mode"] = "repeat"
	case isTrue(raw["extend"]):
		c["mode"] = "extend"
	case str(raw["mode"]) == "each":
		c["mode"] = "each"
	default:
		c["mode"] = "ignore"
	}
	c["delayMs"] = math.Abs(duration) * unit(str(raw["units"]), triggerUnits, 1)
	c["resetPayload"] = str(raw["reset"])
	c["separateTopics"] = firstNonEmpty(str(raw["bytopic"]), "all") != "all"
	if topic := str(raw["topic"]); c["separateTopics"] == true && topic != "" && topic != "topic" {
		w.add("trigger: messages are told apart by msg.topic, not by msg.%s", topic)
	}
	if isTrue(raw["overrideDelay"]) {
		w.add("trigger: msg.delay does not change the delay")
	}
	if num(raw["outputs"]) == 2 {
		w.add("trigger: there is one output; the second message leaves it, too")
	}
}

// triggerPayload converts one of the two payloads; def is what Node-RED
// sends for an empty one.
func triggerPayload(opType, op, def string, w *warnings) map[string]any {
	switch opType {
	case "pay", "payl":
		return map[string]any{"type": "msg", "value": "payload"}
	case "nul":
		return map[string]any{}
	case "date":
		if op == def {
			op = ""
		}
		return typed("date", op)
	case "", "val", "str":
		op = firstNonEmpty(op, def)
		if opType == "val" {
			switch op {
			case "true", "false":
				return typed("bool", op)
			case "null":
				return typed("json", op)
			}
		}
		return typed("str", op)
	default:
		return typed(valueType(opType, w), op)
	}
}

func exportTrigger(c map[string]any, out Raw) {
	out["op1type"], out["op1"] = "pay", ""
	if c["firstPayload"] != nil {
		out["op1type"], out["op1"] = exportTriggerPayload(c["firstPayload"])
	}
	out["op2type"], out["op2"] = exportTriggerPayload(c["secondPayload"])
	if out["op2type"] == "pay" && str(c["secondFrom"]) == "latest" {
		out["op2type"] = "payl"
	}
	duration := num(c["delayMs"])
	out["extend"] = "false"
	switch str(c["mode"]) {
	case "extend":
		out["extend"] = "true"
	case "repeat":
		duration = -duration
	case "", "each":
		out["mode"] = "each" // Node-RED ignores messages that come meanwhile
	}
	out["duration"], out["units"] = str(duration), "ms"
	out["reset"] = str(c["resetPayload"])
	out["bytopic"], out["topic"], out["outputs"] = "all", "topic", 1.0
	if boolean(c["separateTopics"]) {
		out["bytopic"] = "topic"
	}
}

func exportTriggerPayload(v any) (string, string) {
	vt, value := typedOf(v)
	switch {
	case vt == "":
		return "nul", ""
	case vt == "msg" && value == "payload":
		return "pay", ""
	default:
		return vt, value
	}
}

func importFilter(raw Raw, c map[string]any, w *warnings) {
	switch mode := firstNonEmpty(str(raw["func"]), "rbe"); mode {
	case "rbe", "rbei":
		c["mode"], c["skipFirst"] = "rbe", mode == "rbei"
	case "deadband", "deadbandEq":
		c["mode"], c["exclusive"] = "deadband", mode == "deadband"
	case "narrowband", "narrowbandEq":
		c["mode"], c["exclusive"] = "narrowband", mode == "narrowbandEq"
	default:
		w.add("rbe: mode %q is not supported; \"block unless value changes\" was used", mode)
		c["mode"] = "rbe"
	}
	gap, percent := strings.CutSuffix(str(raw["gap"]), "%")
	c["gap"], c["gapUnit"] = num(gap), "value"
	if percent {
		c["gapUnit"] = "percent"
	}
	c["compareWith"] = "passed"
	if str(raw["inout"]) == "in" {
		c["compareWith"] = "last"
	}
	if str(raw["start"]) != "" {
		w.add("rbe: a start value is not supported; the first value passes")
	}
	c["property"] = ref("msg", firstNonEmpty(str(raw["property"]), "payload"))
	c["separateTopics"] = str(raw["septopics"]) != "false"
	if topic := firstNonEmpty(str(raw["topi"]), "topic"); topic != "topic" && c["separateTopics"] == true {
		w.add("rbe: messages are told apart by msg.topic, not by msg.%s", topic)
	}
}

func exportFilter(c map[string]any, out Raw) {
	mode, exclusive := firstNonEmpty(str(c["mode"]), "rbe"), boolean(c["exclusive"])
	switch {
	case mode == "rbe" && boolean(c["skipFirst"]):
		mode = "rbei"
	case mode == "deadband" && !exclusive, mode == "narrowband" && exclusive:
		mode += "Eq"
	}
	out["func"] = mode
	out["gap"] = str(c["gap"])
	if str(c["gapUnit"]) == "percent" {
		out["gap"] = str(c["gap"]) + "%"
	}
	out["inout"] = "out"
	if str(c["compareWith"]) == "last" {
		out["inout"] = "in"
	}
	_, path := refOf(c["property"])
	out["property"], out["topi"] = path, "topic"
	out["septopics"] = boolean(c["separateTopics"])
}

var joinOwn = []string{"groupBy", "onTimeout"}

func importJoin(raw Raw, c map[string]any, w *warnings) {
	switch mode := str(raw["mode"]); mode {
	case "reduce":
		c["mode"] = "reduce"
		c["reduceExp"] = str(raw["reduceExp"])
		c["reduceInit"] = typed(valueType(firstNonEmpty(str(raw["reduceInitType"]), "num"), w), str(raw["reduceInit"]))
		c["reduceRight"] = boolean(raw["reduceRight"])
		c["reduceFixup"] = str(raw["reduceFixup"])
	case "", "auto":
		c["mode"] = "auto"
	case "custom":
		c["mode"] = "custom"
		c["build"] = firstNonEmpty(str(raw["build"]), "array")
		c["whole"] = str(raw["propertyType"]) == "full"
		c["property"] = ref("msg", "payload")
		if c["whole"] == false {
			c["property"] = ref(propertyType(str(raw["propertyType"]), w, "join"), firstNonEmpty(str(raw["property"]), "payload"))
		} else if c["build"] == "string" || c["build"] == "buffer" {
			w.add("join: whole messages cannot become a text or a buffer; their payloads are joined")
			c["whole"] = false
		}
		c["key"] = ref("msg", firstNonEmpty(str(raw["key"]), "topic"))
		c["separator"] = separator(str(raw["joiner"]))
		if str(raw["joinerType"]) == "bin" {
			var values []float64
			if err := json.Unmarshal([]byte(firstNonEmpty(str(raw["joiner"]), "[]")), &values); err != nil {
				w.add("join: the separator %q is no list of bytes; none is used", str(raw["joiner"]))
			}
			data := make([]byte, len(values))
			for i, v := range values {
				data[i] = byte(int(v))
			}
			c["separator"] = base.DelimiterText(data)
		}
		c["count"] = num(raw["count"])
		c["timeoutMs"] = num(raw["timeout"]) * 1000
		c["onTimeout"] = "send"
		c["accumulate"] = isTrue(raw["accumulate"])
		c["useParts"] = raw["useparts"] == nil || isTrue(raw["useparts"])
		copyProperties(joinOwn, raw, c)
	default:
		w.add("join: mode %q is not supported; automatic mode (reassembling split sequences) was used", mode)
		c["mode"] = "auto"
	}
}

func exportJoin(c map[string]any, out Raw) {
	out["build"] = "object"
	out["property"], out["propertyType"] = "payload", "msg"
	switch str(c["mode"]) {
	case "reduce":
		out["mode"] = "reduce"
		out["reduceExp"] = str(c["reduceExp"])
		vt, v := typedOf(c["reduceInit"])
		out["reduceInit"], out["reduceInitType"] = v, firstNonEmpty(vt, "num")
		out["reduceRight"] = boolean(c["reduceRight"])
		out["reduceFixup"] = str(c["reduceFixup"])
	case "custom":
		out["mode"] = "custom"
		out["build"] = firstNonEmpty(str(c["build"]), "array")
		if boolean(c["whole"]) {
			out["propertyType"] = "full"
		} else if pt, path := refOf(c["property"]); path != "" {
			out["property"], out["propertyType"] = path, firstNonEmpty(pt, "msg")
		}
		_, key := refOf(c["key"])
		out["key"] = firstNonEmpty(key, "topic")
		out["joiner"], out["joinerType"] = exportJoiner(str(c["separator"]))
		out["count"] = str(num(c["count"]))
		out["timeout"] = str(num(c["timeoutMs"]) / 1000)
		out["accumulate"] = boolean(c["accumulate"])
		out["useparts"] = boolean(c["useParts"])
		copyProperties(joinOwn, c, out)
	default:
		out["mode"] = "auto"
	}
}

// exportJoiner writes a separator as text if Node-RED has an escape for its
// control characters, else as a list of bytes.
func exportJoiner(setting string) (joiner, kind string) {
	text := exportSeparator(setting)
	if separator(text) == setting && base.DelimiterText([]byte(text)) == strings.ReplaceAll(text, `\`, `\\`) {
		return text, "str"
	}
	data, _ := base.Delimiter(setting)
	list := make([]int, len(data))
	for i, b := range data {
		list[i] = int(b)
	}
	encoded, _ := json.Marshal(list)
	return string(encoded), "bin"
}

var (
	tcpInOwn      = []string{"split", "delimiter", "length", "clientCerts"}
	tcpRequestOwn = []string{"until", "delimiter", "length", "keepDelimiter", "waitMs", "keepOpen"}
)

func importTCPIn(raw Raw, c map[string]any) {
	c["server"] = str(raw["server"]) != "client"
	c["host"] = str(raw["host"])
	c["port"] = num(raw["port"])
	c["datatype"] = bufferType(str(raw["datatype"]))
	c["split"] = "none"
	newline := str(raw["newline"])
	switch {
	case str(raw["datamode"]) == "single":
		c["split"] = "whole"
	case newline == `\n` || newline == "\n":
		c["split"] = "line"
	case newline != "":
		c["split"], c["delimiter"] = "delimiter", separator(newline)
	}
	c["keepDelimiter"] = isTrue(raw["trim"]) // the name is misleading
	c["tls"] = str(raw["tls"])
	c["clientCerts"] = "off"
	copyProperties(tcpInOwn, raw, c)
}

func exportTCPIn(c map[string]any, out Raw) {
	out["server"] = "server"
	if c["server"] == false {
		out["server"] = "client"
	}
	out["host"] = str(c["host"])
	out["port"] = str(num(c["port"]))
	out["datatype"] = str(c["datatype"])
	out["datamode"], out["newline"] = "stream", ""
	switch str(c["split"]) {
	case "whole":
		out["datamode"] = "single"
	case "line":
		out["newline"] = `\n`
	case "delimiter":
		out["newline"] = exportSeparator(str(c["delimiter"]))
		copyProperties(tcpInOwn, c, out)
	case "length":
		copyProperties(tcpInOwn, c, out)
	}
	out["trim"] = boolean(c["keepDelimiter"])
	out["tls"] = str(c["tls"])
	if mode := str(c["clientCerts"]); mode != "" && mode != "off" {
		out["clientCerts"] = mode
	} else {
		delete(out, "clientCerts")
	}
}

func importTCPOut(raw Raw, c map[string]any, w *warnings) {
	c["host"] = str(raw["host"])
	c["port"] = num(raw["port"])
	c["tls"] = str(raw["tls"])
	switch str(raw["beserver"]) {
	case "reply":
		c["mode"], c["closeAfter"] = "reply", isTrue(raw["end"])
		w.add("tcp out: it answers only messages that have msg._session; in Node-RED others go to all connections")
	case "server":
		c["mode"], c["closeAfter"] = "all", isTrue(raw["end"])
		w.add("tcp out: it does not listen on port %s itself; a tcp in node of the same flow has to, its connections get the messages", str(raw["port"]))
	default:
		c["mode"], c["keepOpen"] = "client", !isTrue(raw["end"])
	}
	if isTrue(raw["base64"]) {
		w.add("tcp out: it does not decode Base64; use a base64 node before it")
	}
}

func exportTCPOut(c map[string]any, out Raw) {
	out["host"] = str(c["host"])
	out["port"] = str(num(c["port"]))
	out["tls"] = str(c["tls"])
	out["base64"] = false
	switch str(c["mode"]) {
	case "reply":
		out["beserver"], out["end"] = "reply", boolean(c["closeAfter"])
	case "all":
		out["beserver"], out["end"] = "server", boolean(c["closeAfter"])
	default:
		out["beserver"], out["end"] = "client", !boolean(c["keepOpen"])
	}
}

func importTCPRequest(raw Raw, c map[string]any, w *warnings) {
	c["host"] = str(raw["server"])
	c["port"] = num(raw["port"])
	c["datatype"] = "buffer"
	if str(raw["ret"]) == "string" {
		c["datatype"] = "utf8"
	}
	c["tls"] = str(raw["tls"])
	timeout, own := raw["tout"] // only Go-RED writes it
	if own && num(timeout) > 0 {
		c["timeoutMs"] = num(timeout)
	}
	if own && raw["until"] == nil {
		return // from before there was a choice
	}
	c["until"], c["waitMs"], c["keepOpen"] = "time", math.Max(num(raw["splitc"]), 1), false
	switch str(raw["out"]) {
	case "char":
		c["until"], c["keepDelimiter"] = "delimiter", true
		c["delimiter"] = base.DelimiterText([]byte{endCharacter(str(raw["splitc"]))})
	case "count":
		c["until"], c["length"] = "length", num(raw["splitc"])
	case "sit":
		c["keepOpen"], c["waitMs"] = true, 100.0
		if newline := str(raw["newline"]); newline != "" && c["datatype"] == "utf8" {
			c["until"], c["delimiter"], c["keepDelimiter"] = "delimiter", separator(newline), isTrue(raw["trim"])
		}
		if raw["until"] == nil {
			w.add("tcp request: it gives one reply for each request; for a connection on which the other side speaks unasked use tcp in and tcp out")
		}
	case "immed":
		w.add("tcp request: it always waits for a reply; use tcp out to send without one")
	}
	copyProperties(tcpRequestOwn, raw, c)
}

// endCharacter reads the character that ends a reply as Node-RED does: an
// escape, a number such as 0x03, or the first character.
func endCharacter(s string) byte {
	if strings.HasPrefix(s, "0x") {
		n, _ := strconv.ParseUint(s[2:], 16, 8)
		return byte(n)
	}
	if text := escapes.Replace(s); text != "" {
		return text[0]
	}
	return 0
}

func exportTCPRequest(c map[string]any, out Raw) {
	out["server"] = str(c["host"])
	out["port"] = str(num(c["port"]))
	out["tout"] = str(num(c["timeoutMs"]))
	out["ret"] = "buffer"
	if str(c["datatype"]) == "utf8" {
		out["ret"] = "string"
	}
	out["tls"] = str(c["tls"])
	out["out"], out["splitc"] = "time", "0"
	switch str(c["until"]) {
	case "time":
		out["splitc"] = str(num(c["waitMs"]))
	case "length":
		out["out"], out["splitc"] = "count", str(num(c["length"]))
	case "line":
		out["out"], out["splitc"] = "char", `\n`
	case "delimiter":
		if data, err := base.Delimiter(str(c["delimiter"])); err == nil && len(data) > 0 {
			out["out"], out["splitc"] = "char", "0x"+strconv.FormatUint(uint64(data[len(data)-1]), 16)
		}
	}
	copyProperties(tcpRequestOwn, c, out)
	out["until"] = firstNonEmpty(str(c["until"]), "close")
}
