package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/nodered"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// contextImportReport says what importNodeREDContext copied and what it
// left out.
type contextImportReport struct {
	Global  int
	Flows   int
	Nodes   int
	Skipped []string
}

// importNodeREDContext copies the context of a Node-RED installation (a
// localfilesystem context directory, cfg.ImportContext) into a Go-RED
// localfilesystem store (cfg.ImportContextStore, or the default store).
// It runs with the server stopped, after the flows were imported.
//
// Node-RED keys the context by its flow (tab) IDs, which a Go-RED import
// replaces; node IDs stay. So a node's context goes to the Go-RED flow that
// holds a node of that ID, and a flow's context to the Go-RED flow that
// holds most of the tab's nodes: those listed in the Node-RED flows.json
// (cfg.ImportContextFlows, by default flows.json next to the context
// directory) and those with a context file. What finds no flow is
// skipped and reported. Keys that exist in both are overwritten; other
// Go-RED keys stay.
func importNodeREDContext(cfg Config) (*contextImportReport, error) {
	storeName, err := fileStoreName(cfg)
	if err != nil {
		return nil, err
	}
	dir, err := nodered.ReadContextDir(cfg.ImportContext)
	if err != nil {
		return nil, err
	}
	report := &contextImportReport{}

	tabs := map[string][]string{}
	flowsFile := cfg.ImportContextFlows
	if flowsFile == "" {
		flowsFile = filepath.Join(filepath.Dir(filepath.Clean(cfg.ImportContext)), "flows.json")
	}
	if raw, err := os.ReadFile(flowsFile); err == nil {
		if tabs, err = nodered.TabNodes(raw); err != nil {
			return nil, fmt.Errorf("%s: %w", flowsFile, err)
		}
	} else if cfg.ImportContextFlows != "" || !errors.Is(err, os.ErrNotExist) {
		return nil, err
	} else {
		report.Skipped = append(report.Skipped, "no "+flowsFile+": flows are matched by the nodes that have context only")
	}

	flows, err := state.NewFlowStore(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	loaded, err := flows.LoadAllFlows()
	if err != nil {
		return nil, err
	}
	// nodeFlow: node ID -> Go-RED flow ID ("" when several flows have it).
	nodeFlow := map[string]string{}
	for _, f := range loaded {
		for id := range f.Nodes {
			if other, seen := nodeFlow[id]; seen && other != f.ID {
				nodeFlow[id] = ""
				continue
			}
			nodeFlow[id] = f.ID
		}
	}

	data, err := state.OpenDataDir(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	store, err := state.NewFileContextStorage(data, storeName, time.Hour)
	if err != nil {
		return nil, err
	}
	set := func(scope registry.ContextScope, id string, values map[string]interface{}) {
		ctx := store.Open(scope, id)
		for k, v := range values {
			ctx.Set(k, v)
		}
	}

	if len(dir.Global) > 0 {
		set(registry.ContextScopeGlobal, "", dir.Global)
		report.Global = len(dir.Global)
	}
	for _, tab := range dir.FlowIDs() {
		votes := map[string]int{}
		for _, id := range tabs[tab] {
			votes[nodeFlow[id]]++
		}
		for id := range dir.Nodes[tab] {
			votes[nodeFlow[id]]++
		}
		target := ""
		for flowID, n := range votes {
			if flowID != "" && (target == "" || n > votes[target] || n == votes[target] && flowID < target) {
				target = flowID
			}
		}
		if values, ok := dir.Flows[tab]; ok {
			if target == "" {
				report.Skipped = append(report.Skipped, fmt.Sprintf("flow context of %s: no Go-RED flow holds its nodes", tab))
			} else {
				set(registry.ContextScopeFlow, target, values)
				report.Flows++
			}
		}
		nodeIDs := make([]string, 0, len(dir.Nodes[tab]))
		for id := range dir.Nodes[tab] {
			nodeIDs = append(nodeIDs, id)
		}
		sort.Strings(nodeIDs)
		for _, id := range nodeIDs {
			flowID, ok := nodeFlow[id]
			switch {
			case !ok:
				report.Skipped = append(report.Skipped, fmt.Sprintf("context of node %s: no Go-RED flow has it", id))
			case flowID == "":
				report.Skipped = append(report.Skipped, fmt.Sprintf("context of node %s: several Go-RED flows have it", id))
			default:
				set(registry.ContextScopeNode, flowID+"/"+id, dir.Nodes[tab][id])
				report.Nodes++
			}
		}
	}
	if err := store.Close(); err != nil {
		return nil, err
	}
	return report, nil
}

// fileStoreName is the localfilesystem store the import writes to.
func fileStoreName(cfg Config) (string, error) {
	name := cfg.ImportContextStore
	if name == "" {
		name = "default"
	}
	c, ok := cfg.ContextStorage[name]
	if !ok {
		return "", fmt.Errorf("context store %q is not configured; configure a localfilesystem store (contextStorage) first", name)
	}
	if c.Alias != "" {
		name, c = c.Alias, cfg.ContextStorage[c.Alias]
	}
	if c.Module != contextModuleFile {
		return "", fmt.Errorf("context store %q is %s; the import needs a localfilesystem store", name, c.Module)
	}
	return name, nil
}
