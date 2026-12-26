package nodered

import (
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Everything Node-RED puts on a node besides its configuration.
var structuralKeys = map[string]bool{"id": true, "type": true, "z": true, "g": true, "name": true, "x": true, "y": true, "wires": true, "d": true, "info": true, "l": true, "credentials": true}

// credentialFields maps the credentials Node-RED keeps apart (flows_cred.json,
// or a "credentials" object in an export made with them) to Go-RED config
// properties, per node type. The password ones are secret properties
// (registry.WidgetCredential) and end up in the encrypted credential store.
var credentialFields = map[string]map[string]string{
	"mqtt-broker":  {"user": "username", "password": "password"},
	"http proxy":   {"username": "username", "password": "password"},
	"http request": {"user": "user", "password": "password"},
	"e-mail":       {"userid": "userid", "password": "password"},
	"e-mail in":    {"userid": "userid", "password": "password"},
	// Files uploaded in Node-RED's editor arrive as certdata/keydata/cadata;
	// Go-RED keeps them inline (certType "pem"), the key as a secret.
	"tls-config": {"passphrase": "passphrase", "certdata": "cert", "keydata": "keyPem", "cadata": "ca"},
}

// sameProperties are built-in types whose config properties have Node-RED's
// names: importing and exporting them only converts the value types, as the
// node's schema says.
var sameProperties = map[string]bool{
	"sqlitedb": true, "sqlite": true, "feedparse": true, "e-mail": true, "e-mail in": true,
	"serial-port": true, "serial in": true, "serial out": true, "serial request": true,
}

// importSame copies the properties of a sameProperties type.
func importSame(typ string, raw Raw, c map[string]interface{}, w *warnings) {
	properties, _ := extensionProperties(typ)
	for name, property := range properties {
		value, ok := raw[name]
		if !ok || property.Widget == registry.WidgetCredential {
			continue
		}
		switch property.Type {
		case "number":
			if str(value) != "" {
				c[name] = num(value)
			}
		case "boolean":
			c[name] = boolean(value)
		default:
			c[name] = str(value)
		}
	}
	switch typ {
	case "sqlitedb":
		if boolean(raw["ext"]) {
			w.add("sqlitedb: loading SQLite extensions is not supported")
		}
	case "serial-port":
		for _, pin := range []string{"cts", "dsr"} {
			if v := str(raw[pin]); v != "" && v != "none" {
				w.add("serial-port: %s is an input of the port and cannot be set", strings.ToUpper(pin))
			}
		}
	case "e-mail":
		c["to"] = str(raw["name"])
	case "e-mail in":
		c["checkOn"] = "interval"
		if num(raw["inputs"]) > 0 {
			c["checkOn"] = "input"
		}
	}
}

// exportSame is the reverse of importSame. Numbers become text, as
// Node-RED's editor stores them.
func exportSame(typ string, c map[string]interface{}, out Raw) {
	properties, _ := extensionProperties(typ)
	for name, property := range properties {
		value, ok := c[name]
		if !ok || property.Widget == registry.WidgetCredential {
			continue
		}
		if property.Type == "number" {
			value = str(num(value))
		}
		out[name] = value
	}
	if user := str(c["userid"]); user != "" {
		delete(out, "userid")
		out["credentials"] = map[string]interface{}{"userid": user}
	}
	switch typ {
	case "e-mail":
		out["name"] = str(c["to"])
		delete(out, "to")
	case "e-mail in":
		out["inputs"] = 0.0
		if c["checkOn"] == "input" {
			out["inputs"] = 1.0
		}
		delete(out, "checkOn")
	}
}

// extensionProperties returns the config properties of a type that
// convertConfig has no mapping for but that is registered: an extension
// provides it, with Node-RED's own property names.
func extensionProperties(typ string) (map[string]registry.Property, bool) {
	meta, err := registry.GetGlobalRegistry().GetMetadata(typ)
	return meta.ConfigSchema.Properties, err == nil
}

// importCredentials copies the known credentials of a node into c and warns
// about the rest.
func importCredentials(typ string, raw Raw, c map[string]interface{}, w *warnings) {
	creds, _ := raw["credentials"].(map[string]interface{})
	if len(creds) == 0 {
		return
	}
	fields := credentialFields[typ]
	for k, v := range creds {
		if isCredentialMarker(k) {
			continue // has_password: stored, value not given
		}
		if target, ok := fields[k]; ok {
			c[target] = str(v)
			continue
		}
		w.add("%s: credential %q is not supported and was not imported", typ, k)
	}
}

var unitMs = map[string]float64{
	"milliseconds": 1, "ms": 1, "seconds": 1000, "s": 1000, "second": 1000, "minutes": 60000, "min": 60000, "minute": 60000,
	"hours": 3600000, "hr": 3600000, "hour": 3600000, "day": 86400000, "days": 86400000,
}

var msUnit = map[string]float64{"second": 1000, "minute": 60000, "hour": 3600000, "day": 86400000}

// mqttAnnouncements are the messages of a broker node about its connection.
var mqttAnnouncements = []string{"birth", "close", "will"}

// convertConfig maps a Node-RED node's properties to a Go-RED config. The
// second result is false for node types Go-RED does not know; their raw
// properties are kept so nothing is lost.
func convertConfig(typ string, raw Raw, w *warnings) (map[string]interface{}, bool) {
	c := map[string]interface{}{}
	if _, instance := engine.SubflowID(typ); instance {
		// A subflow instance carries only its property overrides.
		if env := convertEnv(raw["env"], w); len(env) > 0 {
			c["env"] = envConfig(env)
		}
		return c, true
	}
	if sameProperties[typ] {
		importSame(typ, raw, c, w)
		importCredentials(typ, raw, c, w)
		return c, true
	}
	switch typ {
	case "inject":
		importInjectProps(raw, c, w)
		importInjectSchedule(raw, c)
		c["injectOnce"] = boolean(raw["once"])
	case "debug":
		complete := str(raw["complete"])
		switch complete {
		case "true":
			c["output"] = "full"
		case "false", "payload", "":
			c["output"] = "payload"
		default:
			w.add("debug: only msg.payload or the complete message can be shown; %q was replaced by msg.payload", "msg."+complete)
			c["output"] = "payload"
		}
		c["outputToConsole"] = boolean(raw["console"])
		if active, ok := raw["active"]; ok {
			c["enabled"] = boolean(active)
		}
	case "function":
		c["code"] = str(raw["func"])
		c["useMsg"] = true
		c["outputs"] = 1.0
		if outputs, ok := raw["outputs"]; ok {
			c["outputs"] = num(outputs)
		}
		c["initialize"] = str(raw["initialize"])
		c["finalize"] = str(raw["finalize"])
		c["timeout"] = num(raw["timeout"])
		if libs, _ := raw["libs"].([]interface{}); len(libs) > 0 {
			w.add("function: external modules (libs) are not supported; code using them fails until they are removed")
		}
	case "switch":
		switch pt := str(raw["propertyType"]); pt {
		case "jsonata", "env":
			c["property"] = typed(pt, str(raw["property"]))
		default:
			c["property"] = ref(propertyType(pt, w, "switch"), str(raw["property"]))
		}
		c["checkAll"] = str(raw["checkall"]) != "false"
		var rules []interface{}
		items, _ := raw["rules"].([]interface{})
		for _, item := range items {
			rule, _ := item.(map[string]interface{})
			op := str(rule["t"])
			if !switchOperators[op] {
				// Kept in place so the outputs after it still line up with
				// their wires; the node reports the operator at deploy.
				w.add("switch: rule operator %q is not supported; edit the rule before deploying", op)
			}
			converted := map[string]interface{}{"operator": op}
			if _, ok := rule["v"]; ok {
				converted["value"] = typed(valueType(str(rule["vt"]), w), str(rule["v"]))
			}
			if _, ok := rule["v2"]; ok {
				converted["value2"] = typed(valueType(str(rule["v2t"]), w), str(rule["v2"]))
			}
			rules = append(rules, converted)
		}
		if rules == nil {
			rules = []interface{}{}
		}
		c["rules"] = rules
	case "change":
		var rules []interface{}
		items, _ := raw["rules"].([]interface{})
		for _, item := range items {
			rule, _ := item.(map[string]interface{})
			action := str(rule["t"])
			converted := map[string]interface{}{
				"action": action,
				"target": ref(propertyType(str(rule["pt"]), w, "change"), str(rule["p"])),
			}
			switch action {
			case "set":
				converted["value"] = typed(valueType(str(rule["tot"]), w), str(rule["to"]))
			case "change":
				converted["from"] = str(rule["from"])
				converted["to"] = str(rule["to"])
				converted["fromRegex"] = str(rule["fromt"]) == "re"
				if ft := str(rule["fromt"]); ft != "" && ft != "str" && ft != "re" {
					w.add("change: searching for a %s value is not supported; %q is searched as text", ft, str(rule["from"]))
				}
				if tt := str(rule["tot"]); tt != "" && tt != "str" {
					w.add("change: replacing with a %s value is not supported; %q is used as text", tt, str(rule["to"]))
				}
			case "move":
				converted["moveTo"] = ref(propertyType(str(rule["tot"]), w, "change"), str(rule["to"]))
			case "delete":
			default:
				w.add("change: rule type %q is not supported and was dropped", action)
				continue
			}
			rules = append(rules, converted)
		}
		if rules == nil {
			rules = []interface{}{}
		}
		c["rules"] = rules
	case "template":
		c["field"] = firstNonEmpty(str(raw["field"]), "payload")
		c["syntax"] = firstNonEmpty(str(raw["syntax"]), "mustache")
		c["template"] = str(raw["template"])
		c["output"] = firstNonEmpty(str(raw["output"]), "str")
	case "delay":
		switch str(raw["pauseType"]) {
		case "rate", "timed":
			c["mode"] = "rate"
		case "delay", "":
			c["mode"] = "delay"
		default:
			w.add("delay: mode %q is not supported; a fixed delay was used", str(raw["pauseType"]))
			c["mode"] = "delay"
		}
		c["delayMs"] = num(raw["timeout"]) * unit(str(raw["timeoutUnits"]), unitMs, 1000)
		c["rateLimit"] = num(raw["rate"])
		c["rateIntervalMs"] = firstPositive(num(raw["nbRateUnits"]), 1) * unit(str(raw["rateUnits"]), msUnit, 1000)
		c["dropIntermediate"] = boolean(raw["drop"])
	case "trigger":
		c["firstPayload"] = triggerPayload(str(raw["op1type"]), str(raw["op1"]), w)
		c["secondPayload"] = triggerPayload(str(raw["op2type"]), str(raw["op2"]), w)
		c["delayMs"] = num(raw["duration"]) * unit(str(raw["units"]), unitMs, 1)
	case "exec":
		c["command"] = str(raw["command"])
		c["args"] = toInterfaces(strings.Fields(str(raw["append"])))
		addpay := str(raw["addpay"])
		c["appendPayload"] = addpay != "" && addpay != "false"
		if timer := num(raw["timer"]); timer > 0 {
			c["timeoutMs"] = timer * 1000
		}
	case "range":
		c["property"] = ref("msg", firstNonEmpty(str(raw["property"]), "payload"))
		action := str(raw["action"])
		if action == "drop" || action == "" {
			if action == "drop" {
				w.add("range: \"drop\" is not supported; values are scaled instead")
			}
			action = "scale"
		}
		c["action"] = action
		c["minin"], c["maxin"], c["minout"], c["maxout"] = num(raw["minin"]), num(raw["maxin"]), num(raw["minout"]), num(raw["maxout"])
		c["round"] = boolean(raw["round"])
	case "rbe":
		mode := str(raw["func"])
		switch mode {
		case "rbe", "rbei":
			c["mode"] = "rbe"
		case "deadband", "deadbandEq":
			c["mode"] = "deadband"
		default:
			w.add("rbe: mode %q is not supported; \"block unless value changes\" was used", mode)
			c["mode"] = "rbe"
		}
		c["gap"] = num(strings.TrimSuffix(str(raw["gap"]), "%"))
		c["property"] = ref("msg", firstNonEmpty(str(raw["property"]), "payload"))
		c["separateTopics"] = str(raw["septopics"]) != "false"
	case "batch":
		mode := str(raw["mode"])
		if mode != "count" && mode != "interval" {
			w.add("batch: mode %q is not supported; \"count\" was used", mode)
			mode = "count"
		}
		c["mode"] = mode
		c["count"] = num(raw["count"])
		c["intervalMs"] = num(raw["timeout"]) * 1000
	case "split":
		c["property"] = ref("msg", firstNonEmpty(str(raw["property"]), "payload"))
		c["mode"] = ""
		switch kind := str(raw["spltType"]); kind {
		case "bin":
			var separator []int
			data := []byte{}
			err := json.Unmarshal([]byte(str(raw["splt"])), &separator)
			for _, b := range separator {
				data = append(data, byte(b))
			}
			if err != nil || !utf8.Valid(data) {
				w.add("split: a separator of bytes that are no text is not supported; a line break was used")
				data = []byte("\n")
			}
			c["separator"] = string(data)
		case "len":
			w.add("split: pieces of a fixed length are not supported; the text is split at line breaks")
		case "str", "":
			c["separator"] = strings.NewReplacer(`\n`, "\n", `\t`, "\t").Replace(str(raw["splt"]))
		}
	case "join":
		importJoin(raw, c, w)
	case "junction", "link in", "xml", "yaml":
	case "link out":
		c["links"] = toInterfaces(stringList(raw["links"]))
		c["mode"] = "link"
		if str(raw["mode"]) == "return" {
			c["mode"] = "return"
		}
	case "link call":
		c["linkType"] = firstNonEmpty(str(raw["linkType"]), "static")
		c["links"] = ""
		if links := stringList(raw["links"]); len(links) > 0 {
			c["links"] = links[0]
		}
		c["timeout"] = 30.0
		if t := str(raw["timeout"]); t != "" {
			c["timeout"] = num(t)
		}
	case "catch", "status", "complete":
		if scope, ok := raw["scope"].([]interface{}); ok {
			c["scope"] = toInterfaces(stringList(scope))
		} else {
			c["scope"] = []interface{}{}
		}
	case "comment":
		c["text"] = str(raw["info"])
	case "sort":
		if tt := str(raw["targetType"]); tt == "msg" {
			w.add("sort: sorting an array inside a message is not supported; the node sorts message sequences (from split) by msg.payload")
			c["property"] = ref("msg", "payload")
		} else if str(raw["seqKeyType"]) == "jsonata" {
			c["property"] = typed("jsonata", str(raw["seqKey"]))
		} else {
			c["property"] = ref("msg", firstNonEmpty(str(raw["seqKey"]), "payload"))
		}
		c["descending"] = str(raw["order"]) == "descending"
	case "csv":
		c["delimiter"] = firstNonEmpty(str(raw["sep"]), ",")
		c["hasHeaderRow"] = str(raw["hdrin"]) == "true" || num(raw["hdrin"]) > 0
		c["columns"] = toInterfaces(splitCSVList(str(raw["temp"])))
	case "html":
		c["selector"] = str(raw["tag"])
		c["ret"] = firstNonEmpty(str(raw["ret"]), "html")
	case "json":
		c["pretty"] = boolean(raw["pretty"])
	case "file":
		c["filename"] = typed(fileNameType(str(raw["filenameType"])), str(raw["filename"]))
		switch str(raw["overwriteFile"]) {
		case "true":
			c["action"] = "overwrite"
		case "delete":
			c["action"] = "delete"
		default:
			c["action"] = "append"
		}
		c["appendNewline"] = boolean(raw["appendNewline"])
		c["createDir"] = boolean(raw["createDir"])
		if str(raw["encoding"]) == "base64" {
			c["encoding"] = "base64"
		} else {
			c["encoding"] = "utf8"
		}
	case "file in":
		c["filename"] = typed(fileNameType(str(raw["filenameType"])), str(raw["filename"]))
		format := str(raw["format"])
		if format == "stream" {
			w.add("file in: \"stream\" is not supported; the file is read as a whole")
			format = ""
		}
		c["format"] = format
		c["allProps"] = boolean(raw["allProps"])
	case "watch":
		c["files"] = str(raw["files"])
		c["recursive"] = boolean(raw["recursive"])
	case "http in":
		c["method"] = strings.ToUpper(firstNonEmpty(str(raw["method"]), "get"))
		c["path"] = str(raw["url"])
		c["upload"] = boolean(raw["upload"])
		c["skipBodyParsing"] = boolean(raw["skipBodyParsing"])
		copyProperties(endpointProperties, raw, c)
	case "http request":
		method := strings.ToUpper(str(raw["method"]))
		if method == "" || method == "USE" {
			if method == "USE" {
				w.add("http request: the method from msg.method is not supported; GET was used")
			}
			method = "GET"
		}
		c["method"] = method
		c["url"] = typed("str", str(raw["url"]))
		c["ret"] = firstNonEmpty(str(raw["ret"]), "txt")
		if boolean(raw["retAuto"]) { // from Go-RED, see the export
			c["ret"] = "auto"
		}
		if tls := str(raw["tls"]); tls != "" {
			c["tls"] = tls
		}
		if proxy := str(raw["proxy"]); proxy != "" {
			c["proxy"] = proxy
		}
		// Node-RED flows from before authType had basic whenever a user
		// was set.
		copyProperties(requestProperties, raw, c)
		copyProperties(bufferProperties, raw, c)
		if boolean(raw["senderr"]) {
			c["senderr"] = true
		}
		c["authType"] = "none"
		switch auth := str(raw["authType"]); auth {
		case "basic", "digest", "bearer", "profile":
			c["authType"] = auth
		case "":
			if creds, _ := raw["credentials"].(map[string]interface{}); str(creds["user"]) != "" {
				c["authType"] = "basic"
			}
		}
		headers := map[string]interface{}{}
		if list, ok := raw["headers"].([]interface{}); ok {
			for _, item := range list {
				h, _ := item.(map[string]interface{})
				key := firstNonEmpty(str(h["keyValue"]), str(h["keyType"]))
				if key != "" && key != "other" {
					headers[key] = firstNonEmpty(str(h["valueValue"]), str(h["valueType"]))
				}
			}
		}
		c["headers"] = headers
	case "http response":
		if code := num(raw["statusCode"]); code > 0 {
			c["statusCode"] = code
		}
		if headers, ok := raw["headers"].(map[string]interface{}); ok {
			c["headers"] = headers
		}
		copyProperties(responseProperties, raw, c)
	case "mqtt in":
		c["broker"] = str(raw["broker"])
		c["topic"] = str(raw["topic"])
		c["qos"] = num(raw["qos"])
		c["datatype"] = firstNonEmpty(str(raw["datatype"]), "utf8")
		if num(raw["inputs"]) > 0 {
			w.add("mqtt in: subscribing by messages is not supported; enter the topic")
		}
		if boolean(raw["nl"]) {
			w.add("mqtt in: not receiving one's own messages is not supported")
		}
	case "mqtt out":
		c["broker"] = str(raw["broker"])
		c["topic"] = str(raw["topic"])
		c["qos"] = num(raw["qos"])
		c["retain"] = boolean(raw["retain"])
		for _, name := range []string{"respTopic", "contentType", "userProps", "correl", "expiry"} {
			if str(raw[name]) != "" {
				w.add("mqtt out: %s cannot be set in the node; set it in the message, for example msg.responseTopic", name)
			}
		}
		copyProperties(bufferProperties, raw, c)
	case "mqtt-broker":
		host := str(raw["broker"])
		port := firstNonEmpty(str(raw["port"]), "1883")
		if !strings.Contains(host, "://") {
			scheme := "tcp://"
			if boolean(raw["usetls"]) {
				scheme = "mqtts://"
			}
			host = scheme + host
		}
		c["url"] = host + ":" + port
		c["clientId"] = str(raw["clientid"])
		c["keepAliveSec"] = firstPositive(num(raw["keepalive"]), 60)
		c["cleanSession"] = str(raw["cleansession"]) != "false"
		if c["protocolVersion"] = "3.1.1"; str(raw["protocolVersion"]) == "5" {
			c["protocolVersion"] = "5"
			c["sessionExpirySec"] = num(raw["sessionExpiry"])
			if str(raw["userProps"]) != "" {
				w.add("mqtt-broker: user properties of the connection are not supported")
			}
		}
		for _, when := range mqttAnnouncements {
			topic := str(raw[when+"Topic"])
			if topic == "" {
				continue
			}
			c[when+"Topic"], c[when+"Payload"] = topic, str(raw[when+"Payload"])
			c[when+"Qos"], c[when+"Retain"] = num(raw[when+"Qos"]), boolean(raw[when+"Retain"])
			if more, _ := raw[when+"Msg"].(map[string]any); len(more) > 0 && c["protocolVersion"] == "5" {
				w.add("mqtt-broker: the properties of its own messages (birth, close, will) are not supported")
			}
		}
		if raw["autoConnect"] == false {
			w.add("mqtt-broker: it always connects by itself")
		}
		c["useTLS"] = boolean(raw["usetls"])
		if boolean(raw["usetls"]) { // Node-RED keeps an unused one
			c["tls"] = str(raw["tls"])
		}
	case "tcp in":
		c["server"] = str(raw["server"]) != "client"
		c["host"] = str(raw["host"])
		c["port"] = num(raw["port"])
		c["datatype"] = bufferType(str(raw["datatype"]))
		c["splitLines"] = str(raw["newline"]) != ""
		c["tls"] = str(raw["tls"])
		c["clientCerts"] = firstNonEmpty(str(raw["clientCerts"]), "off")
	case "tcp out":
		c["host"] = str(raw["host"])
		c["port"] = num(raw["port"])
		c["tls"] = str(raw["tls"])
	case "tcp request":
		c["host"] = str(raw["server"])
		c["port"] = num(raw["port"])
		c["datatype"] = "buffer"
		if tout := num(raw["tout"]); tout > 0 {
			c["timeoutMs"] = tout
		}
		c["tls"] = str(raw["tls"])
	case "udp in":
		c["port"] = num(raw["port"])
		c["datatype"] = bufferType(str(raw["datatype"]))
	case "udp out":
		c["host"] = str(raw["addr"])
		c["port"] = num(raw["port"])
	case "websocket in", "websocket out":
		c["server"] = firstNonEmpty(str(raw["server"]), str(raw["client"]))
		copyProperties(websocketProperties, raw, c)
	case "websocket-listener":
		c["path"] = str(raw["path"])
		copyProperties(endpointProperties, raw, c)
	case "websocket-client":
		c["url"] = str(raw["path"])
		c["tls"] = str(raw["tls"])
	case "tls-config":
		c["certType"] = "files"
		c["cert"] = str(raw["cert"])
		c["key"] = str(raw["key"])
		c["ca"] = str(raw["ca"])
		if creds, _ := raw["credentials"].(map[string]interface{}); str(creds["certdata"]) != "" || str(creds["keydata"]) != "" || str(creds["cadata"]) != "" {
			// Uploaded files win over paths, as in Node-RED; Go-RED has one
			// source for all three, so the paths go.
			if str(raw["cert"]) != "" || str(raw["key"]) != "" || str(raw["ca"]) != "" {
				w.add("tls-config: uploaded certificates and file paths are mixed; only the uploaded ones were imported")
			}
			c["certType"] = "pem"
			c["cert"], c["ca"] = "", ""
			delete(c, "key")
		}
		switch str(raw["certType"]) {
		case "pfx":
			c["certType"], c["cert"], c["ca"] = "p12", "", ""
			delete(c, "key")
			c["p12"] = str(raw["p12"])
			if str(raw["p12"]) == "" {
				w.add("tls-config: an uploaded PKCS#12 file cannot be imported; put the file on the server and enter its path")
			}
		case "env":
			c["certType"], c["cert"], c["key"], c["ca"] = "env", envName(raw["certEnv"]), envName(raw["keyEnv"]), envName(raw["caEnv"])
		}
		c["servername"] = str(raw["servername"])
		c["verifyServerCert"] = str(raw["verifyservercert"]) != "false"
	case "http proxy":
		c["url"] = str(raw["url"])
		c["noProxy"] = toInterfaces(stringList(raw["noproxy"]))
	default:
		for k, v := range raw {
			if !structuralKeys[k] {
				c[k] = v
			}
		}
		if props, ok := extensionProperties(typ); ok {
			creds, _ := raw["credentials"].(map[string]interface{})
			for k, v := range creds {
				if _, defined := props[k]; defined && !isCredentialMarker(k) {
					c[k] = v
				}
			}
			return c, false
		}
		importCredentials(typ, raw, c, w)
		return c, false
	}
	importCredentials(typ, raw, c, w)
	return c, true
}

// copyProperties copies the named properties that are set.
func copyProperties(names []string, from, to map[string]interface{}) {
	for _, name := range names {
		if v, ok := from[name]; ok {
			to[name] = v
		}
	}
}

// exportConfig maps a Go-RED config back to Node-RED properties.
func exportConfig(typ string, c map[string]interface{}) Raw {
	out := Raw{}
	if sameProperties[typ] {
		exportSame(typ, c, out)
		return out
	}
	switch typ {
	case "inject":
		exportInjectProps(c, out)
		exportInjectSchedule(c, out)
		out["once"] = boolean(c["injectOnce"])
	case "debug":
		if str(c["output"]) == "full" {
			out["complete"] = "true"
		} else {
			out["complete"] = "payload"
		}
		out["console"] = boolean(c["outputToConsole"])
		out["tosidebar"] = true
		if enabled, ok := c["enabled"]; ok {
			out["active"] = boolean(enabled)
		} else {
			out["active"] = true
		}
	case "function":
		out["func"] = str(c["code"])
		out["outputs"] = 1.0
		if n, ok := c["outputs"].(float64); ok {
			out["outputs"] = n
		}
		out["initialize"] = str(c["initialize"])
		out["finalize"] = str(c["finalize"])
		out["timeout"] = num(c["timeout"])
		out["libs"] = []interface{}{}
	case "switch":
		pt, path := refOf(c["property"])
		if pt == "jsonata" || pt == "env" {
			_, path = typedOf(c["property"])
		}
		out["property"], out["propertyType"] = path, pt
		out["checkall"] = strconv.FormatBool(c["checkAll"] != false)
		var rules []interface{}
		items, _ := c["rules"].([]interface{})
		for _, item := range items {
			rule, _ := item.(map[string]interface{})
			exported := map[string]interface{}{"t": str(rule["operator"])}
			if v, ok := rule["value"]; ok {
				vt, value := typedOf(v)
				exported["v"], exported["vt"] = value, vt
			}
			if v, ok := rule["value2"]; ok {
				vt, value := typedOf(v)
				exported["v2"], exported["v2t"] = value, vt
			}
			rules = append(rules, exported)
		}
		if rules == nil {
			rules = []interface{}{}
		}
		out["rules"] = rules
		out["outputs"] = len(rules)
	case "change":
		var rules []interface{}
		items, _ := c["rules"].([]interface{})
		for _, item := range items {
			rule, _ := item.(map[string]interface{})
			action := str(rule["action"])
			pt, path := refOf(rule["target"])
			exported := map[string]interface{}{"t": action, "p": path, "pt": pt}
			switch action {
			case "set":
				vt, value := typedOf(rule["value"])
				exported["to"], exported["tot"] = value, vt
			case "change":
				exported["from"] = str(rule["from"])
				exported["to"] = str(rule["to"])
				if boolean(rule["fromRegex"]) {
					exported["fromt"] = "re"
				} else {
					exported["fromt"] = "str"
				}
				exported["tot"] = "str"
			case "move":
				mt, mpath := refOf(rule["moveTo"])
				exported["to"], exported["tot"] = mpath, mt
			}
			rules = append(rules, exported)
		}
		if rules == nil {
			rules = []interface{}{}
		}
		out["rules"] = rules
	case "template":
		out["field"] = str(c["field"])
		out["fieldType"] = "msg"
		out["syntax"] = str(c["syntax"])
		out["template"] = str(c["template"])
		out["output"] = str(c["output"])
	case "delay":
		out["pauseType"] = firstNonEmpty(str(c["mode"]), "delay")
		out["timeout"] = str(num(c["delayMs"]) / 1000)
		out["timeoutUnits"] = "seconds"
		out["rate"] = str(num(c["rateLimit"]))
		out["nbRateUnits"] = str(num(c["rateIntervalMs"]) / 1000)
		out["rateUnits"] = "second"
		out["drop"] = boolean(c["dropIntermediate"])
	case "trigger":
		out["op1type"], out["op1"] = exportTriggerPayload(c["firstPayload"])
		out["op2type"], out["op2"] = exportTriggerPayload(c["secondPayload"])
		out["duration"] = str(num(c["delayMs"]))
		out["units"] = "ms"
	case "exec":
		out["command"] = str(c["command"])
		out["append"] = strings.Join(stringList(c["args"]), " ")
		if boolean(c["appendPayload"]) {
			out["addpay"] = "payload"
		} else {
			out["addpay"] = ""
		}
		out["timer"] = str(num(c["timeoutMs"]) / 1000)
	case "range":
		_, path := refOf(c["property"])
		out["property"] = path
		out["action"] = str(c["action"])
		out["minin"], out["maxin"], out["minout"], out["maxout"] = str(c["minin"]), str(c["maxin"]), str(c["minout"]), str(c["maxout"])
		out["round"] = boolean(c["round"])
	case "rbe":
		out["func"] = firstNonEmpty(str(c["mode"]), "rbe")
		out["gap"] = str(c["gap"])
		_, path := refOf(c["property"])
		out["property"] = path
		out["septopics"] = boolean(c["separateTopics"])
	case "batch":
		out["mode"] = str(c["mode"])
		out["count"] = str(num(c["count"]))
		out["timeout"] = str(num(c["intervalMs"]) / 1000)
	case "split":
		out["splt"] = strings.NewReplacer("\n", `\n`, "\t", `\t`).Replace(str(c["separator"]))
		out["spltType"] = "str"
		out["property"] = "payload"
		if pt, path := refOf(c["property"]); (pt == "" || pt == "msg") && path != "" {
			out["property"] = path
		}
	case "link out":
		out["links"] = toInterfaces(exportLinks(c["links"]))
		out["mode"] = firstNonEmpty(str(c["mode"]), "link")
	case "link call":
		out["links"] = toInterfaces(exportLinks(c["links"]))
		out["linkType"] = firstNonEmpty(str(c["linkType"]), "static")
		timeout := 30.0
		if t, ok := c["timeout"]; ok {
			timeout = num(t)
		}
		out["timeout"] = strconv.FormatFloat(timeout, 'f', -1, 64)
	case "catch", "status", "complete":
		scope := stringList(c["scope"])
		if len(scope) == 0 {
			out["scope"] = nil
		} else {
			out["scope"] = toInterfaces(scope)
		}
	case "comment":
		out["info"] = str(c["text"])
	case "join":
		if str(c["mode"]) == "reduce" {
			out["mode"] = "reduce"
			out["reduceExp"] = str(c["reduceExp"])
			vt, v := typedOf(c["reduceInit"])
			out["reduceInit"], out["reduceInitType"] = v, firstNonEmpty(vt, "num")
			out["reduceRight"] = boolean(c["reduceRight"])
			out["reduceFixup"] = str(c["reduceFixup"])
		} else {
			out["mode"] = "auto"
		}
		out["build"] = "object"
		out["property"], out["propertyType"] = "payload", "msg"
	case "sort":
		out["target"], out["targetType"] = "", "seq"
		if pt, path := refOf(c["property"]); pt == "jsonata" {
			_, expr := typedOf(c["property"])
			out["seqKey"], out["seqKeyType"] = expr, "jsonata"
		} else {
			out["seqKey"], out["seqKeyType"] = path, "msg"
		}
		if boolean(c["descending"]) {
			out["order"] = "descending"
		} else {
			out["order"] = "ascending"
		}
	case "csv":
		out["sep"] = str(c["delimiter"])
		if boolean(c["hasHeaderRow"]) {
			out["hdrin"] = "1"
		} else {
			out["hdrin"] = ""
		}
		out["temp"] = strings.Join(stringList(c["columns"]), ",")
	case "html":
		out["tag"] = str(c["selector"])
		out["ret"] = str(c["ret"])
	case "json":
		out["pretty"] = boolean(c["pretty"])
	case "file":
		vt, value := typedOf(c["filename"])
		out["filename"], out["filenameType"] = value, vt
		switch str(c["action"]) {
		case "overwrite":
			out["overwriteFile"] = "true"
		case "delete":
			out["overwriteFile"] = "delete"
		default:
			out["overwriteFile"] = "false"
		}
		out["appendNewline"] = boolean(c["appendNewline"])
		out["createDir"] = boolean(c["createDir"])
		out["encoding"] = firstNonEmpty(str(c["encoding"]), "none")
	case "file in":
		vt, value := typedOf(c["filename"])
		out["filename"], out["filenameType"] = value, vt
		out["format"] = str(c["format"])
		out["allProps"] = boolean(c["allProps"])
	case "watch":
		out["files"] = str(c["files"])
		out["recursive"] = boolean(c["recursive"])
	case "http in":
		out["method"] = strings.ToLower(str(c["method"]))
		out["url"] = str(c["path"])
		out["upload"] = boolean(c["upload"])
		out["skipBodyParsing"] = boolean(c["skipBodyParsing"])
		copyProperties(endpointProperties, c, out)
	case "http request":
		out["method"] = str(c["method"])
		_, url := typedOf(c["url"])
		out["url"] = url
		// Node-RED has no "auto"; with text the flow sees most answers alike.
		out["ret"] = str(c["ret"])
		if ret := str(c["ret"]); ret == "" || ret == "auto" {
			out["ret"], out["retAuto"] = "txt", true
		}
		out["tls"] = str(c["tls"])
		out["proxy"] = str(c["proxy"])
		var headers []interface{}
		if m, ok := c["headers"].(map[string]interface{}); ok {
			for _, key := range sortedStringKeys(m) {
				headers = append(headers, map[string]interface{}{"keyType": "other", "keyValue": key, "valueType": "other", "valueValue": str(m[key])})
			}
		}
		if headers == nil {
			headers = []interface{}{}
		}
		out["headers"] = headers
		if auth := str(c["authType"]); auth != "" && auth != "none" {
			out["authType"] = auth
		} else {
			out["authType"] = ""
		}
		copyProperties(requestProperties, c, out)
		copyProperties(bufferProperties, c, out)
		out["senderr"] = boolean(c["senderr"])
		if user := str(c["user"]); user != "" {
			out["credentials"] = map[string]interface{}{"user": user}
		}
	case "http response":
		out["statusCode"] = str(num(c["statusCode"]))
		if out["headers"] = c["headers"]; c["headers"] == nil {
			out["headers"] = map[string]interface{}{}
		}
		copyProperties(responseProperties, c, out)
	case "mqtt in":
		out["broker"] = str(c["broker"])
		out["topic"] = str(c["topic"])
		out["qos"] = str(num(c["qos"]))
		out["datatype"] = firstNonEmpty(str(c["datatype"]), "auto")
	case "mqtt out":
		out["broker"] = str(c["broker"])
		out["topic"] = str(c["topic"])
		out["qos"] = str(num(c["qos"]))
		out["retain"] = strconv.FormatBool(boolean(c["retain"]))
		copyProperties(bufferProperties, c, out)
	case "mqtt-broker":
		host, port := splitHostPort(str(c["url"]))
		out["broker"], out["port"] = host, port
		out["clientid"] = str(c["clientId"])
		out["keepalive"] = str(num(c["keepAliveSec"]))
		out["cleansession"] = c["cleanSession"] != false
		scheme, _, _ := strings.Cut(str(c["url"]), "://")
		out["usetls"] = boolean(c["useTLS"]) || slices.Contains([]string{"mqtts", "ssl", "tls", "tcps", "mqtt+ssl", "wss"}, scheme)
		if boolean(c["useTLS"]) {
			out["tls"] = str(c["tls"])
		}
		out["protocolVersion"] = "4"
		if str(c["protocolVersion"]) == "5" {
			out["protocolVersion"] = "5"
			if out["sessionExpiry"] = c["sessionExpirySec"]; c["sessionExpirySec"] == nil {
				out["sessionExpiry"] = 604800.0 // the default here; none there
			}
		}
		for _, when := range mqttAnnouncements {
			topic := str(c[when+"Topic"])
			out[when+"Topic"] = topic
			if topic != "" {
				out[when+"Payload"], out[when+"Qos"] = str(c[when+"Payload"]), str(num(c[when+"Qos"]))
				out[when+"Retain"] = strconv.FormatBool(c[when+"Retain"] != false)
			}
		}
		if user := str(c["username"]); user != "" {
			// Node-RED keeps the user name with the credentials; the
			// password is never exported.
			out["credentials"] = map[string]interface{}{"user": user}
		}
	case "tcp in":
		if c["server"] == false {
			out["server"] = "client"
		} else {
			out["server"] = "server"
		}
		out["host"] = str(c["host"])
		out["port"] = str(num(c["port"]))
		out["datatype"] = str(c["datatype"])
		if boolean(c["splitLines"]) {
			out["newline"] = "\\n"
		} else {
			out["newline"] = ""
		}
		out["datamode"] = "stream"
		out["tls"] = str(c["tls"])
		if mode := str(c["clientCerts"]); mode != "" && mode != "off" {
			out["clientCerts"] = mode // only Go-RED asks for them; kept for the way back
		}
	case "tcp out":
		out["host"] = str(c["host"])
		out["port"] = str(num(c["port"]))
		out["beserver"] = "client"
		out["tls"] = str(c["tls"])
	case "tcp request":
		out["server"] = str(c["host"])
		out["port"] = str(num(c["port"]))
		out["tout"] = str(num(c["timeoutMs"]))
		out["out"] = "time"
		out["tls"] = str(c["tls"])
	case "udp in":
		out["port"] = str(num(c["port"]))
		out["datatype"] = str(c["datatype"])
	case "udp out":
		out["addr"] = str(c["host"])
		out["port"] = str(num(c["port"]))
	case "websocket in", "websocket out":
		out["server"] = str(c["server"])
		copyProperties(websocketProperties, c, out)
	case "websocket-listener":
		out["path"] = str(c["path"])
		copyProperties(endpointProperties, c, out)
	case "websocket-client":
		out["path"] = str(c["url"])
		out["tls"] = str(c["tls"])
	case "tls-config":
		switch c["certType"] {
		case "p12":
			out["certType"], out["p12"] = "pfx", str(c["p12"])
			out["cert"], out["key"], out["ca"] = "", "", ""
		case "env":
			out["certType"] = "env"
			out["certEnv"], out["keyEnv"], out["caEnv"] = str(c["cert"]), str(c["key"]), str(c["ca"])
			out["cert"], out["key"], out["ca"] = "", "", ""
		case "pem":
			// Node-RED keeps inline material as uploaded files; the key is
			// a secret and never part of an export.
			creds := map[string]interface{}{}
			if cert := str(c["cert"]); cert != "" {
				creds["certdata"] = cert
			}
			if ca := str(c["ca"]); ca != "" {
				creds["cadata"] = ca
			}
			out["cert"], out["key"], out["ca"] = "", "", ""
			if len(creds) > 0 {
				out["credentials"] = creds
			}
		default:
			out["cert"] = str(c["cert"])
			out["key"] = str(c["key"])
			out["ca"] = str(c["ca"])
		}
		out["servername"] = str(c["servername"])
		out["verifyservercert"] = c["verifyServerCert"] != false
	case "http proxy":
		out["url"] = str(c["url"])
		out["noproxy"] = toInterfaces(stringList(c["noProxy"]))
		if user := str(c["username"]); user != "" {
			out["credentials"] = map[string]interface{}{"username": user}
		}
	default:
		for k, v := range c {
			if !structuralKeys[k] && k != unknownConfigKey {
				out[k] = v
			}
		}
	}
	return out
}

var switchOperators = map[string]bool{
	"eq": true, "neq": true, "lt": true, "lte": true, "gt": true, "gte": true, "btwn": true, "cont": true, "regex": true,
	"true": true, "false": true, "null": true, "nnull": true, "empty": true, "nempty": true, "else": true,
	"jsonata_exp": true,
}

// importJoin maps the join node: automatic mode and reduce mode carry
// over; manual mode (assemble by count, timeout or msg.complete) is not
// supported and becomes automatic with a warning.
func importJoin(raw Raw, c map[string]interface{}, w *warnings) {
	switch mode := str(raw["mode"]); mode {
	case "reduce":
		c["mode"] = "reduce"
		c["reduceExp"] = str(raw["reduceExp"])
		c["reduceInit"] = typed(valueType(firstNonEmpty(str(raw["reduceInitType"]), "num"), w), str(raw["reduceInit"]))
		c["reduceRight"] = boolean(raw["reduceRight"])
		c["reduceFixup"] = str(raw["reduceFixup"])
	case "", "auto":
		c["mode"] = "auto"
	default:
		w.add("join: mode %q is not supported; automatic mode (reassembling split sequences) was used", mode)
		c["mode"] = "auto"
	}
}

// importInjectProps maps Node-RED's inject properties ({p, v, vt}; the
// payload and topic entries keep their values in the legacy payload,
// payloadType and topic fields) to the configured message (literal values)
// and typed props (timestamps, expressions, context, env, buffers).
// Flows older than the props list only have the legacy fields.
func importInjectProps(raw Raw, c map[string]interface{}, w *warnings) {
	msg := map[string]interface{}{}
	var props []interface{}
	items, hasProps := raw["props"].([]interface{})
	if !hasProps {
		items = []interface{}{
			map[string]interface{}{"p": "payload"},
			map[string]interface{}{"p": "topic", "vt": "str"},
		}
	}
	for _, item := range items {
		m, _ := item.(map[string]interface{})
		p := str(m["p"])
		v, vt := str(m["v"]), str(m["vt"])
		switch p {
		case "":
			continue
		case "payload":
			if _, own := m["v"]; !own {
				v, vt = str(raw["payload"]), str(raw["payloadType"])
			}
		case "topic":
			if _, own := m["v"]; !own {
				v, vt = str(raw["topic"]), "str"
			}
			if vt == "" || vt == "str" {
				if v != "" {
					c["topic"] = v
				}
				continue
			}
		}
		switch vt {
		case "", "str":
			msg[p] = v
		case "num":
			msg[p] = num(v)
		case "bool":
			msg[p] = v == "true"
		case "json":
			var decoded interface{}
			if err := json.Unmarshal([]byte(v), &decoded); err == nil {
				msg[p] = decoded
				break
			}
			w.add("inject: property %q is not valid JSON; it was kept as text", p)
			msg[p] = v
		case "date", "jsonata", "bin", "env", "flow", "global":
			props = append(props, map[string]interface{}{"property": p, "value": typed(vt, v)})
		default:
			w.add("inject: property %q has type %q, which is not supported; the value is used as text", p, vt)
			msg[p] = v
		}
	}
	c["payload"] = msg
	if props != nil {
		c["props"] = props
	}
}

// exportInjectProps writes the configured message and props as Node-RED
// inject properties, with the payload and topic also in the legacy fields
// older Node-RED versions read.
func exportInjectProps(c map[string]interface{}, out Raw) {
	msg, _ := c["payload"].(map[string]interface{})
	var props []interface{}
	add := func(p, v, vt string) {
		entry := map[string]interface{}{"p": p}
		if p == "payload" {
			out["payload"], out["payloadType"] = v, vt
		} else if p == "topic" && vt == "str" {
			out["topic"] = v
		} else {
			entry["v"], entry["vt"] = v, vt
		}
		if p == "topic" && vt == "str" {
			entry["vt"] = "str"
		}
		props = append(props, entry)
	}
	keys := make([]string, 0, len(msg))
	for k := range msg {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch v := msg[k].(type) {
		case string:
			add(k, v, "str")
		case float64:
			add(k, strconv.FormatFloat(v, 'f', -1, 64), "num")
		case bool:
			add(k, strconv.FormatBool(v), "bool")
		default:
			b, _ := json.Marshal(v)
			add(k, string(b), "json")
		}
	}
	items, _ := c["props"].([]interface{})
	for _, item := range items {
		m, _ := item.(map[string]interface{})
		vt, v := typedOf(m["value"])
		add(str(m["property"]), v, vt)
	}
	if topic := str(c["topic"]); topic != "" {
		add("topic", topic, "str")
	}
	if _, ok := out["payload"]; !ok {
		out["payload"], out["payloadType"] = "", "str"
	}
	if _, ok := out["topic"]; !ok {
		out["topic"] = ""
	}
	if props == nil {
		props = []interface{}{}
	}
	out["props"] = props
}

func propertyType(pt string, w *warnings, node string) string {
	switch pt {
	case "", "msg":
		return "msg"
	case "flow", "global":
		return pt
	default:
		w.add("%s: property type %q is not supported; msg was used", node, pt)
		return "msg"
	}
}

func valueType(vt string, w *warnings) string {
	switch vt {
	case "", "str":
		return "str"
	case "num", "bool", "json", "env", "msg", "flow", "global", "jsonata", "date", "bin", "re":
		return vt
	default:
		w.add("value type %q is not supported; the value is used as a string", vt)
		return "str"
	}
}

func triggerPayload(opType, op string, w *warnings) map[string]interface{} {
	switch opType {
	case "pay", "payl":
		return map[string]interface{}{"type": "msg", "value": "payload"}
	case "nul":
		return map[string]interface{}{}
	case "date":
		w.add("trigger: a timestamp payload is not supported; a string was used")
		return typed("str", op)
	case "":
		return typed("str", op)
	default:
		return typed(valueType(opType, w), op)
	}
}

func exportTriggerPayload(v interface{}) (string, string) {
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

func fileNameType(t string) string {
	switch t {
	case "msg", "flow", "global", "env", "str":
		return t
	default:
		return "str"
	}
}

func bufferType(t string) string {
	if t == "utf8" {
		return "utf8"
	}
	return "buffer"
}

func unit(name string, table map[string]float64, fallback float64) float64 {
	if factor, ok := table[name]; ok {
		return factor
	}
	return fallback
}

func firstPositive(value, fallback float64) float64 {
	if value > 0 {
		return value
	}
	return fallback
}

func splitCSVList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// envName is the variable in "NAME" or "${NAME}".
func envName(value interface{}) string {
	return strings.TrimSuffix(strings.TrimPrefix(str(value), "${"), "}")
}

func splitHostPort(url string) (string, string) {
	rest := url
	if i := strings.Index(rest, "://"); i >= 0 {
		rest = rest[i+3:]
	}
	if i := strings.LastIndex(rest, ":"); i >= 0 {
		return rest[:i], rest[i+1:]
	}
	return rest, "1883"
}

func sortedStringKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sortStrings(keys)
	return keys
}
