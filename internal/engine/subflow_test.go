package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubflowID(t *testing.T) {
	id, ok := SubflowID("subflow:abc")
	assert.True(t, ok)
	assert.Equal(t, "abc", id)
	_, ok = SubflowID("subflow:")
	assert.False(t, ok)
	_, ok = SubflowID("function")
	assert.False(t, ok)
}

func TestSubflowValidate(t *testing.T) {
	valid := func() *Subflow {
		sf := NewSubflow("s", "S")
		sf.Nodes["a"] = &Node{ID: "a", Type: "function"}
		sf.Connections = []NodeConnection{
			{SourceNode: SubflowInputNode, SourcePort: "0", TargetNode: "a", TargetPort: "input"},
			{SourceNode: "a", SourcePort: "0", TargetNode: SubflowOutputNode, TargetPort: "0"},
		}
		return sf
	}
	require.NoError(t, valid().Validate())

	cases := map[string]func(*Subflow){
		"no name":        func(s *Subflow) { s.Name = " " },
		"two inputs":     func(s *Subflow) { s.Inputs = append(s.Inputs, SubflowPort{}) },
		"input missing":  func(s *Subflow) { s.Inputs = nil },
		"unknown output": func(s *Subflow) { s.Connections[1].TargetPort = "1" },
		"unknown node":   func(s *Subflow) { s.Connections[0].TargetNode = "zzz" },
		"bad group":      func(s *Subflow) { s.Groups = map[string]*Group{"g": {ID: "g", Nodes: []string{"nope"}}} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			sf := valid()
			mutate(sf)
			assert.Error(t, sf.Validate())
		})
	}
}

func TestValidateGroups(t *testing.T) {
	nodes := map[string]*Node{"a": {ID: "a"}, "b": {ID: "b"}}
	assert.NoError(t, validateGroups(map[string]*Group{
		"outer": {ID: "outer", Nodes: []string{"inner", "a"}},
		"inner": {ID: "inner", Nodes: []string{"b"}},
	}, nodes))
	assert.Error(t, validateGroups(map[string]*Group{
		"g1": {ID: "g1", Nodes: []string{"a"}},
		"g2": {ID: "g2", Nodes: []string{"a"}},
	}, nodes), "a node in two groups")
	assert.Error(t, validateGroups(map[string]*Group{
		"g1": {ID: "g1", Nodes: []string{"g2"}},
		"g2": {ID: "g2", Nodes: []string{"g1"}},
	}, nodes), "a cycle")
	assert.Error(t, validateGroups(map[string]*Group{"g1": {ID: "x"}}, nodes), "stored under another ID")
}

func TestFlowCloneCopiesGroups(t *testing.T) {
	f := NewFlow("f", "F")
	f.Groups = map[string]*Group{"g": {ID: "g", Nodes: []string{}}}
	c := f.Clone()
	c.Groups["g"].Name = "changed"
	assert.Empty(t, f.Groups["g"].Name)
}
