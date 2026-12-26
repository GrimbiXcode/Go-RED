package main

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/instance"
)

func TestInstanceSettings(t *testing.T) {
	load := func(args ...string) (Config, error) {
		cfg, _, err := loadConfig(args, envOf(map[string]string{"GORED_INSTANCE_NAME": "Press 1", "GORED_INSTANCE_LABELS": "plant=berlin, line=1"}))
		return cfg, err
	}
	cfg, err := load()
	require.NoError(t, err)
	assert.Equal(t, InstanceConfig{Name: "Press 1", Labels: map[string]string{"plant": "berlin", "line": "1"}}, cfg.Instance)
	assert.Equal(t, "line=1,plant=berlin", formatLabels(cfg.Instance.Labels))
	cfg, err = load("-instance-labels", "line=2")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"line": "2"}, cfg.Instance.Labels)
	for _, bad := range []string{"line", "a=1,a=2", "a-b=1"} {
		_, err = load("-instance-labels", bad)
		assert.Error(t, err, bad)
	}
}

func TestInstanceIsShown(t *testing.T) {
	h, _, tokens, _ := accessServer(t, adminauth.PermissionRead, adminauth.Permission("dashboard:home"))
	instance.Set(instance.Identity{ID: "x", Name: `a"b`, Labels: map[string]string{"line": "2"}})
	t.Cleanup(func() { instance.Set(instance.Identity{}) })
	reader := bearer(tokens[adminauth.PermissionRead])
	assert.Contains(t, serve(h, request("GET", "/metrics", reader)).Body.String(), `gored_instance_info{id="x",name="a\"b",line="2"} 1`)

	me := func(token string) dto.Access {
		var access dto.Access
		require.NoError(t, json.Unmarshal(serve(h, request("GET", "/api/me", bearer(token))).Body.Bytes(), &access))
		return access
	}
	assert.Equal(t, &dto.Instance{ID: "x", Name: `a"b`, Labels: map[string]string{"line": "2"}}, me(tokens[adminauth.PermissionRead]).Instance)
	assert.Nil(t, me(tokens["dashboard:home"]).Instance, "a screen in the hall need not know")
}
