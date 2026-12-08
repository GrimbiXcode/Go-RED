package nodered

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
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
	assert.Equal(t, "u", flow.Nodes["b"].Config["username"])
	assert.Equal(t, "pw", flow.Nodes["b"].Config["password"])
	assert.NotContains(t, flow.Nodes["x"].Config, "credentials", "unknown credentials are not kept in the clear")
	assert.Contains(t, strings.Join(result.Warnings, "\n"), `credential "token"`)

	exported := Export(flow, nil)
	for _, n := range exported {
		if n["id"] == "b" {
			assert.Equal(t, map[string]interface{}{"user": "u"}, n["credentials"])
			assert.NotContains(t, n, "password")
		}
	}
}
