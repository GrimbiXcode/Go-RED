// Package packs decides which node types are in the binary. Importing it
// registers them.
//
// A normal build ("industrial") has everything. With the build tag "core" the
// packs below are left out; "with_<pack>" adds one again:
//
//	go build -tags core ./cmd/go-red
//	go build -tags core,with_modbus ./cmd/go-red
//
// A pack is a file with that build constraint, blank imports of its node
// packages and a call of include, and an entry in all.
package packs

import (
	"slices"

	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// Pack is a group of node types that a build can leave out.
type Pack struct {
	Name string
	// Types are its node types, each with its secret properties.
	Types map[string][]string
}

// all are the packs there are, in this build or not. The types are written
// down because a build without a pack knows nothing else of it.
var all = []Pack{
	{Name: "bacnet", Types: map[string][]string{"bacnet discover": nil, "bacnet read": nil, "bacnet subscribe": nil, "bacnet write": nil, "bacnet-device": nil, "bacnet-network": nil}},
	{Name: "files", Types: map[string][]string{"s3": nil, "s3 in": nil, "s3-bucket": {"secretKey"}, "sftp": nil, "sftp in": nil, "sftp-server": {"passphrase", "password", "privateKey"}}},
	{Name: "influx", Types: map[string][]string{"influxdb query": nil, "influxdb write": nil, "influxdb-connection": {"password", "token"}}},
	{Name: "kafka", Types: map[string][]string{"kafka in": nil, "kafka out": nil, "kafka-cluster": {"password"}}},
	{Name: "knx", Types: map[string][]string{"knx in": nil, "knx out": nil, "knx read": nil, "knx-gateway": nil}},
	{Name: "logix", Types: map[string][]string{"logix read": nil, "logix write": nil, "logix-plc": nil}},
	{Name: "modbus", Types: map[string][]string{"modbus read": nil, "modbus write": nil, "modbus-device": nil}},
	{Name: "opcua", Types: map[string][]string{"opcua browse": nil, "opcua method": nil, "opcua read": nil, "opcua subscribe": nil, "opcua write": nil, "opcua-endpoint": {"password"}}},
	{Name: "s7", Types: map[string][]string{"s7 read": nil, "s7 write": nil, "s7-plc": nil}},
	{Name: "serial", Types: map[string][]string{"serial in": nil, "serial out": nil, "serial request": nil, "serial-port": nil}},
	{Name: "sql", Types: map[string][]string{"sql insert": nil, "sql query": nil, "sql-connection": {"password"}}},
}

var included = map[string]bool{}

func include(name string) { included[name] = true }

// Included returns the names of the packs in this build.
func Included() []string {
	names := []string{}
	for _, p := range all {
		if included[p.Name] {
			names = append(names, p.Name)
		}
	}
	return names
}

// Absent returns the node types this build lacks.
func Absent() map[string]registry.AbsentType {
	types := map[string]registry.AbsentType{}
	for _, p := range all {
		if !included[p.Name] {
			for t, secrets := range p.Types {
				types[t] = registry.AbsentType{Pack: p.Name, Secrets: secrets}
			}
		}
	}
	return types
}

// Variant names the build: "industrial" with every pack, "core" with none,
// otherwise "custom".
func Variant() string {
	switch n := len(Included()); {
	case n == len(all):
		return "industrial"
	case n == 0:
		return "core"
	}
	return "custom"
}

// Names returns every pack there is.
func Names() []string {
	names := make([]string, 0, len(all))
	for _, p := range all {
		names = append(names, p.Name)
	}
	slices.Sort(names)
	return names
}
