package registry

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveEnv(t *testing.T) {
	one := 1.0
	meta := NodeMetadata{
		OutputsFrom: &OutputsFrom{Property: "outputs"},
		ConfigSchema: Schema{Properties: map[string]Property{
			"host":     {Type: "string"},
			"port":     {Type: "number", Min: &one},
			"tls":      {Type: "boolean"},
			"mode":     {Type: "string", Widget: WidgetSelect, Options: []Option{{Value: "a"}, {Value: "b"}}},
			"password": {Type: "string", Widget: WidgetCredential, VisibleWhen: &Condition{Property: "tls", Values: []string{"true"}}},
			"broker":   {Type: "string", Widget: WidgetNodeSelect},
			"code":     {Type: "string", Widget: WidgetCode, Language: "javascript"},
			"outputs":  {Type: "number"},
			"rules":    {Type: "array", Widget: WidgetList, Items: &Schema{Properties: map[string]Property{"limit": {Type: "number"}}}},
			"headers":  {Type: "object", Widget: WidgetKeyValue},
			"value":    {Type: "object", Widget: WidgetTypedInput},
		}},
	}
	vars := map[string]string{"HOST": "plc-1", "PORT": "502", "ON": "true", "OFF": "false", "MODE": "b", "BAD": "x"}
	lookup := func(name string, credential bool) (string, error) {
		if name == "PASS" {
			if !credential {
				return "", errors.New("is a secret")
			}
			return "pw", nil
		}
		v, ok := vars[name]
		if !ok {
			return "", errors.New("no " + name)
		}
		return v, nil
	}

	config := map[string]any{
		"host": "${HOST}", "port": "${PORT}", "tls": "${ON}", "mode": "${MODE}", "password": "${PASS}",
		"broker": "${HOST}", "code": "${HOST}", "other": "x ${HOST}", "extra": "${HOST}",
		"rules":   []any{map[string]any{"limit": 5.0}, map[string]any{"limit": "${PORT}"}},
		"headers": map[string]any{"X": "${HOST}"},
		"value":   map[string]any{"type": "env", "value": "${HOST}"},
	}
	got, err := meta.ResolveEnv(config, lookup)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"host": "plc-1", "port": 502.0, "tls": true, "mode": "b", "password": "pw",
		"broker": "${HOST}", "code": "${HOST}", "other": "x ${HOST}", "extra": "plc-1",
		"rules":   []any{map[string]any{"limit": 5.0}, map[string]any{"limit": 502.0}},
		"headers": map[string]any{"X": "plc-1"},
		"value":   map[string]any{"type": "env", "value": "${HOST}"},
	}, got)
	assert.Equal(t, "${HOST}", config["host"], "the definition keeps the reference")
	assert.Equal(t, "${PORT}", config["rules"].([]any)[1].(map[string]any)["limit"])

	for name, c := range map[string]struct {
		config map[string]any
		want   string
	}{
		"unknown name":  {map[string]any{"host": "${NO}"}, "host: no NO"},
		"no number":     {map[string]any{"port": "${BAD}"}, "port: ${BAD} is not a number"},
		"below minimum": {map[string]any{"port": "${ZERO}"}, "port: ${ZERO} must be at least 1"},
		"no boolean":    {map[string]any{"tls": "${BAD}"}, "tls: ${BAD} is neither true nor false"},
		"no choice":     {map[string]any{"mode": "${BAD}"}, "mode: ${BAD} is not one of the choices"},
		"in a list":     {map[string]any{"rules": []any{map[string]any{"limit": "${BAD}"}}}, "rules: 1: limit: ${BAD} is not a number"},
		"secret":        {map[string]any{"host": "${PASS}"}, "host: is a secret"},
		"outputs":       {map[string]any{"outputs": "${PORT}"}, "outputs: this setting cannot be a parameter (${PORT})"},
	} {
		vars["ZERO"] = "0"
		_, err := meta.ResolveEnv(c.config, lookup)
		assert.EqualError(t, err, c.want, name)
	}

	_, err = meta.ResolveEnv(map[string]any{"tls": "${OFF}", "password": "${NO}"}, lookup)
	assert.NoError(t, err, "a hidden setting does not count")
	same := map[string]any{"host": "x"}
	got, err = meta.ResolveEnv(same, lookup)
	require.NoError(t, err)
	got["host"] = "y"
	assert.Equal(t, "y", same["host"], "no copy without need")
}

func TestEnvNamesIn(t *testing.T) {
	got := map[string]bool{}
	EnvNamesIn(map[string]any{
		"a":    "${A}",
		"list": []any{map[string]any{"type": "env", "value": "B"}, map[string]any{"type": "str", "value": "NOT"}},
		"func": "const x = env.get('C') + env.get( \"D\" ); // env.other('NOT')",
		"expr": "$env('E') & 'x'", "payloadType": "env", "payload": "F", "text": "x ${NOT} y",
	}, func(name string, needed bool) { got[name] = needed })
	assert.Equal(t, map[string]bool{"A": true, "B": true, "C": false, "D": false, "E": false, "F": true}, got)
}

func TestIsReference(t *testing.T) {
	for v, want := range map[any]bool{"${A}": true, "${secret:a}": true, "${A} ": false, "$A": false, "${1}": false, "": false, 5: false, nil: false} {
		assert.Equal(t, want, IsReference(v), "%v", v)
	}
}
