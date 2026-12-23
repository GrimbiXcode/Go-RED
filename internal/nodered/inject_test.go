package nodered

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImportInjectSchedule(t *testing.T) {
	cases := []struct {
		name string
		raw  Raw
		want map[string]interface{}
	}{
		{"none", Raw{"repeat": "", "crontab": ""}, map[string]interface{}{"repeat": "none"}},
		{"interval", Raw{"repeat": "2.5"}, map[string]interface{}{"repeat": "interval", "interval": 2500.0}},
		{"time", Raw{"crontab": "05 08 * * 1,2,3,4,5"},
			map[string]interface{}{"repeat": "time", "at": "08:05", "days": "1,2,3,4,5"}},
		{"time every day", Raw{"crontab": "00 12 * * *"},
			map[string]interface{}{"repeat": "time", "at": "12:00", "days": "*"}},
		{"between", Raw{"crontab": "*/15 9-16 * * 1,5"},
			map[string]interface{}{"repeat": "between", "betweenEvery": 15.0, "betweenStart": 9.0, "betweenEnd": 17.0, "days": "1,5"}},
		{"between one hour", Raw{"crontab": "*/5 7 * * *"},
			map[string]interface{}{"repeat": "between", "betweenEvery": 5.0, "betweenStart": 7.0, "betweenEnd": 8.0, "days": "*"}},
		{"cron", Raw{"crontab": "0  */2 1 * *"}, map[string]interface{}{"repeat": "cron", "crontab": "0 */2 1 * *"}},
		{"once delay", Raw{"once": true, "onceDelay": "0.5"}, map[string]interface{}{"repeat": "none", "onceDelay": 500.0}},
	}
	for _, tc := range cases {
		c := map[string]interface{}{}
		importInjectSchedule(tc.raw, c)
		assert.Equal(t, tc.want, c, tc.name)
	}
}

func TestExportInjectSchedule(t *testing.T) {
	cases := []struct {
		name            string
		c               map[string]interface{}
		repeat, crontab string
	}{
		{"legacy interval", map[string]interface{}{"interval": 5000.0}, "5", ""},
		{"legacy manual", map[string]interface{}{}, "", ""},
		{"none", map[string]interface{}{"repeat": "none", "interval": 5000.0}, "", ""},
		{"time", map[string]interface{}{"repeat": "time", "at": "8:05", "days": "1-5"}, "", "05 08 * * 1,2,3,4,5"},
		{"time all days", map[string]interface{}{"repeat": "time", "at": "12:00", "days": "0-6"}, "", "00 12 * * *"},
		{"between", map[string]interface{}{"repeat": "between", "betweenEvery": 15.0, "betweenStart": 9.0, "betweenEnd": 17.0, "days": "*"}, "", "*/15 9-16 * * *"},
		{"between wrap", map[string]interface{}{"repeat": "between", "betweenEvery": 30.0, "betweenStart": 22.0, "betweenEnd": 6.0, "days": "7"}, "", "*/30 22-23,0-5 * * 0"},
		{"cron", map[string]interface{}{"repeat": "cron", "crontab": "0 0 1 * *"}, "", "0 0 1 * *"},
	}
	for _, tc := range cases {
		out := Raw{}
		exportInjectSchedule(tc.c, out)
		assert.Equal(t, tc.repeat, out["repeat"], tc.name)
		assert.Equal(t, tc.crontab, out["crontab"], tc.name)
	}
}

func TestInjectScheduleRoundTrip(t *testing.T) {
	for _, crontab := range []string{"05 08 * * 1,3", "*/15 9-16 * * *", "*/5 7 * * 0,6", "0 0 1 * *"} {
		c := map[string]interface{}{}
		importInjectSchedule(Raw{"crontab": crontab}, c)
		out := Raw{}
		exportInjectSchedule(c, out)
		assert.Equal(t, crontab, out["crontab"])
	}
}

func TestImportCredentials(t *testing.T) {
	data := `[
 {"id":"tab","type":"tab","label":"T"},
 {"id":"b","type":"mqtt-broker","broker":"localhost","port":"1883","credentials":{"user":"u","password":"pw"}},
 {"id":"o","type":"mqtt out","z":"tab","topic":"t","broker":"b","wires":[]},
 {"id":"x","type":"ui_thing","z":"tab","credentials":{"token":"secret"},"wires":[]}
]`
	result, err := Import([]byte(data))
	if !assert.NoError(t, err) {
		return
	}
	flow := result.Flows[0]
	assert.Equal(t, "u", result.Shared["b"].Config["username"])
	assert.Equal(t, "pw", result.Shared["b"].Config["password"])
	assert.NotContains(t, flow.Nodes["x"].Config, "credentials", "unknown credentials are not kept in the clear")
	assert.Contains(t, strings.Join(result.Warnings, "\n"), `credential "token"`)

	exported := Export(flow, nil, []*engine.Node{result.Shared["b"]})
	for _, n := range exported {
		if n["id"] == "b" {
			assert.Equal(t, map[string]interface{}{"user": "u"}, n["credentials"])
			assert.NotContains(t, n, "password")
		}
	}
}

func TestImportHTTPRequestAndTLSCredentials(t *testing.T) {
	data := `[
 {"id":"tab","type":"tab","label":"T"},
 {"id":"tls","type":"tls-config","cert":"/c.pem","key":"/k.pem","credentials":{"passphrase":"pp"}},
 {"id":"h1","type":"http request","z":"tab","method":"GET","url":"http://x","authType":"digest","tls":"tls","credentials":{"user":"u","password":"pw"},"wires":[[]]},
 {"id":"h2","type":"http request","z":"tab","method":"GET","url":"http://x","credentials":{"user":"old"},"wires":[[]]},
 {"id":"h3","type":"http request","z":"tab","method":"GET","url":"http://x","authType":"bearer","credentials":{"password":"tok"},"wires":[[]]},
 {"id":"h4","type":"http request","z":"tab","method":"GET","url":"http://x","wires":[[]]}
]`
	result, err := Import([]byte(data))
	require.NoError(t, err)
	flow := result.Flows[0]
	assert.Equal(t, "pp", result.Shared["tls"].Config["passphrase"])
	h1 := flow.Nodes["h1"].Config
	assert.Equal(t, "digest", h1["authType"])
	assert.Equal(t, "u", h1["user"])
	assert.Equal(t, "pw", h1["password"])
	assert.Equal(t, "basic", flow.Nodes["h2"].Config["authType"], "a user without authType is basic, as in older Node-RED")
	assert.Equal(t, "bearer", flow.Nodes["h3"].Config["authType"])
	assert.Equal(t, "tok", flow.Nodes["h3"].Config["password"])
	assert.Equal(t, "none", flow.Nodes["h4"].Config["authType"])
	assert.Empty(t, result.Warnings)

	for _, n := range Export(flow, nil, slices.Collect(maps.Values(result.Shared))) {
		switch n["id"] {
		case "h1":
			assert.Equal(t, "digest", n["authType"])
			assert.Equal(t, map[string]interface{}{"user": "u"}, n["credentials"])
		case "h4":
			assert.Equal(t, "", n["authType"])
			assert.NotContains(t, n, "credentials")
		case "tls":
			assert.NotContains(t, n, "credentials")
			assert.NotContains(t, n, "passphrase")
		}
	}
}

// TestImportTLSUploadedFiles: certificates uploaded in Node-RED's editor
// arrive as credentials certdata/keydata/cadata and become inline PEM, the
// key a secret; the export gives cert and CA back the same way, never the key.
func TestImportTLSUploadedFiles(t *testing.T) {
	data := `[
 {"id":"tab","type":"tab","label":"T"},
 {"id":"up","type":"tls-config","cert":"","key":"","ca":"","credentials":{"certdata":"CERT","keydata":"KEY","cadata":"CA"}},
 {"id":"mix","type":"tls-config","cert":"","key":"/k.pem","ca":"","credentials":{"certdata":"CERT"}},
 {"id":"files","type":"tls-config","cert":"/c.pem","key":"/k.pem","ca":"/ca.pem"},
 {"id":"h1","type":"http request","z":"tab","url":"https://x","tls":"up","wires":[[]]},
 {"id":"h2","type":"http request","z":"tab","url":"https://x","tls":"mix","wires":[[]]},
 {"id":"h3","type":"http request","z":"tab","url":"https://x","tls":"files","wires":[[]]}
]`
	result, err := Import([]byte(data))
	require.NoError(t, err)
	flow := result.Flows[0]
	up := result.Shared["up"].Config
	assert.Equal(t, "pem", up["certType"])
	assert.Equal(t, "CERT", up["cert"])
	assert.Equal(t, "KEY", up["keyPem"])
	assert.Equal(t, "CA", up["ca"])
	assert.NotContains(t, up, "key")
	assert.Equal(t, "pem", result.Shared["mix"].Config["certType"])
	assert.Equal(t, "files", result.Shared["files"].Config["certType"])
	assert.Equal(t, "/k.pem", result.Shared["files"].Config["key"])
	require.Len(t, result.Warnings, 1)
	assert.Contains(t, result.Warnings[0], "mixed")

	for _, n := range Export(flow, nil, slices.Collect(maps.Values(result.Shared))) {
		switch n["id"] {
		case "up":
			assert.Equal(t, map[string]interface{}{"certdata": "CERT", "cadata": "CA"}, n["credentials"])
			assert.Equal(t, "", n["key"])
		case "files":
			assert.Equal(t, "/k.pem", n["key"])
			assert.NotContains(t, n, "credentials")
		}
	}
}
