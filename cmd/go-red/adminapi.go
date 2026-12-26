package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"sort"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/nodered"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// The Node-RED-compatible admin API (docs/PROTOCOL.md, "Node-RED admin
// API"): GET/POST /flows, GET/POST/PUT/DELETE /flow/:id, GET /nodes and
// GET /settings, in Node-RED's formats, next to Go-RED's own /api. Tools
// written for Node-RED (node-red-admin, deploy scripts, CI jobs) work
// against it. Flows travel in the flows.json format, converted by
// internal/nodered both ways; secrets never leave the server (a stored one
// shows as credentials.has_<field>).

// adminAPIVersion reads the Node-RED-API-Version header: "v1" (the
// default) or "v2".
func adminAPIVersion(r *http.Request) string {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Node-RED-API-Version")), "v2") {
		return "v2"
	}
	return "v1"
}

// writeAdminError answers in Node-RED's error format {code, message}.
func writeAdminError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"code": code, "message": message})
}

// writeAdminEngineError maps an engine error like writeEngineError, in
// Node-RED's format.
func writeAdminEngineError(w http.ResponseWriter, err error) {
	status := statusForError(err)
	if status == http.StatusInternalServerError {
		slog.Error("admin API request failed", "err", err)
		writeAdminError(w, status, "unexpected_error", "internal error")
		return
	}
	code := "invalid_request"
	if status == http.StatusNotFound {
		code = "not_found"
	}
	writeAdminError(w, status, code, err.Error())
}

// wantsEditorPage reports whether a GET is a browser navigation to an
// editor route (the editor's /flow/:id is also Node-RED's admin route).
func wantsEditorPage(r *http.Request) bool {
	accept := r.Header.Get("Accept")
	return r.Method == http.MethodGet && strings.Contains(accept, "text/html") && !strings.Contains(accept, "application/json")
}

// isAdminAPIPath reports whether p belongs to the Node-RED admin API.
func isAdminAPIPath(p string) bool {
	switch {
	case p == "/flows", p == "/flow", strings.HasPrefix(p, "/flow/"),
		p == "/nodes", strings.HasPrefix(p, "/nodes/"),
		p == "/settings", strings.HasPrefix(p, "/context/"):
		return true
	}
	return false
}

// unmaskNodes takes the placeholders of stored secrets out of masked
// copies and reports, per node ID, which secret properties are set.
func (s *server) unmaskNodes(nodes map[string]*engine.Node, set map[string][]string) {
	for id, n := range nodes {
		for _, field := range s.registry.SecretFields(n.Type) {
			if v, ok := n.Config[field]; ok {
				if registry.IsReference(v) || v == registry.SecretPlaceholder {
					set[id] = append(set[id], field)
				}
				delete(n.Config, field)
			}
		}
	}
}

// nodeREDConfig is the whole configuration as Node-RED's flows.json: every
// flow in tab order (a flow that is not running is a disabled tab), every
// subflow and the shared config nodes, secrets as has_<field> markers.
func (s *server) nodeREDConfig() []nodered.Raw {
	flows := s.engine.GetAllFlows()
	subflows := s.engine.GetAllSubflows()
	sort.Slice(subflows, func(i, j int) bool { return subflows[i].ID < subflows[j].ID })
	set := map[string][]string{}
	for _, f := range flows {
		s.unmaskNodes(f.Nodes, set)
	}
	for _, sf := range subflows {
		s.unmaskNodes(sf.Nodes, set)
	}
	shared := s.sharedNodes()
	s.unmaskNodes(nodesByID(shared), set)
	raws := nodered.ExportAll(flows, subflows, shared, func(id string) bool { return !s.engine.IsDeployed(id) })
	nodered.MarkCredentials(raws, set)
	return raws
}

// handleAdminGetFlows answers GET /flows: the flows.json array (v1) or
// {flows, rev} (v2).
func (s *server) handleAdminGetFlows(w http.ResponseWriter, r *http.Request) {
	raws := s.nodeREDConfig()
	if adminAPIVersion(r) == "v2" {
		writeJSON(w, http.StatusOK, map[string]any{"flows": raws, "rev": nodered.Revision(raws)})
		return
	}
	writeJSON(w, http.StatusOK, raws)
}

// adminImport converts a flows.json array for the admin API: disabled tabs
// become flows that do not run, tab and subflow IDs become Go-RED IDs.
func adminImport(data []byte) (*nodered.ImportResult, error) {
	result, err := nodered.ImportWithOptions(data, nodered.Options{StopDisabledTabs: true})
	if err != nil {
		return nil, err
	}
	rename := map[string]string{}
	taken := map[string]string{}
	claim := func(id string) error {
		next := nodered.AdminID(id)
		if other, dup := taken[next]; dup && other != id {
			return fmt.Errorf("the IDs %q and %q are the same here (%q)", other, id, next)
		}
		if next == engine.SharedFlowID {
			return fmt.Errorf("the ID %q is reserved", id)
		}
		taken[next] = id
		rename[id] = next
		return engine.ValidateFlowID(next)
	}
	for _, f := range result.Flows {
		if err := claim(f.ID); err != nil {
			return nil, err
		}
	}
	for _, sf := range result.Subflows {
		if err := claim(sf.ID); err != nil {
			return nil, err
		}
	}
	result.RenameIDs(rename)
	return result, nil
}

// keepSecrets marks every secret property a node does not set with the
// placeholder, so the engine keeps the stored value: Node-RED clients send
// a credential only when it changed.
func (s *server) keepSecrets(nodes map[string]*engine.Node) {
	for _, n := range nodes {
		for _, field := range s.registry.SecretFields(n.Type) {
			if _, ok := n.Config[field]; !ok {
				if n.Config == nil {
					n.Config = map[string]any{}
				}
				n.Config[field] = registry.SecretPlaceholder
			}
		}
	}
}

// sameContent reports whether two flow definitions hold the same nodes,
// wires, groups, name and description.
func sameContent(a, b *engine.Flow) bool {
	return a.Name == b.Name && a.Description == b.Description &&
		reflect.DeepEqual(a.Nodes, b.Nodes) && reflect.DeepEqual(a.Connections, b.Connections) && reflect.DeepEqual(a.Groups, b.Groups)
}

// applyResult writes the flows and subflows of an admin import into the
// engine: existing ones are replaced (keeping their settings and stored
// secrets), new ones added, at the given tab order from firstOrder on.
// It returns the IDs of flows whose content changed or that are new.
func (s *server) applyResult(result *nodered.ImportResult, firstOrder int) (map[string]bool, error) {
	changedSubflows := false
	for _, sf := range result.Subflows {
		sanitizeSubflow(sf)
		if sf.Name == "" {
			sf.Name = "Imported subflow"
		}
		s.keepSecrets(sf.Nodes)
		if _, err := s.engine.GetSubflow(sf.ID); err == nil {
			imported := sf
			if _, err := s.engine.UpdateSubflow(sf.ID, func(cur *engine.Subflow) error {
				id, created := cur.ID, cur.CreatedAt
				*cur = *imported.Clone()
				cur.ID, cur.CreatedAt = id, created
				return nil
			}); err != nil {
				return nil, err
			}
		} else if _, err := s.engine.CreateSubflow(sf); err != nil {
			return nil, err
		}
		changedSubflows = true
	}
	if changedSubflows {
		s.notify.SubflowsChanged()
	}

	changed := map[string]bool{}
	for i, flow := range result.Flows {
		flow.Name = strings.TrimSpace(sanitizeString(flow.Name))
		if flow.Name == "" {
			flow.Name = "Imported flow"
		}
		flow.Description = sanitizeString(flow.Description)
		s.sanitizeNodes(flow)
		s.keepSecrets(flow.Nodes)
		order := firstOrder + i
		if current, err := s.engine.GetFlow(flow.ID); err == nil {
			incoming := flow
			var differs bool
			if _, err := s.engine.UpdateFlow(flow.ID, func(f *engine.Flow) error {
				f.Name, f.Description = incoming.Name, incoming.Description
				f.Nodes, f.Connections, f.Groups = incoming.Nodes, incoming.Connections, incoming.Groups
				f.Order = order
				return nil
			}); err != nil {
				return nil, err
			}
			after, err := s.engine.GetFlow(flow.ID)
			if err != nil {
				return nil, err
			}
			differs = !sameContent(current, after)
			if differs || !s.engine.IsDeployed(flow.ID) {
				changed[flow.ID] = true
			}
		} else {
			flow.Order = order
			if err := s.engine.AddFlow(flow); err != nil {
				return nil, err
			}
			changed[flow.ID] = true
		}
		s.notify.FlowChanged(flow.ID)
	}
	return changed, nil
}

// applyShared replaces the shared config nodes by those of an admin import.
func (s *server) applyShared(nodes map[string]*engine.Node) error {
	for id, n := range nodes {
		n.Type, n.Name = sanitizeString(n.Type), sanitizeString(n.Name)
		if meta, err := s.registry.GetMetadata(n.Type); err == nil && meta.Category != engine.ConfigCategory {
			slog.Warn("a node without a flow was left out", "node", id, "type", n.Type)
			delete(nodes, id)
		}
	}
	before, err := s.engine.GetFlow(engine.SharedFlowID)
	if err != nil || len(before.Nodes)+len(nodes) == 0 {
		return err
	}
	if _, err := s.engine.UpdateFlow(engine.SharedFlowID, func(f *engine.Flow) error {
		f.Nodes = nodes
		return nil
	}); err != nil {
		return err
	}
	s.notify.FlowChanged(engine.SharedFlowID)
	return nil
}

// carrySecrets marks what an admin import leaves out of its secrets. Those of
// a config node that moved between a flow and the shared ones go with it.
func (s *server) carrySecrets(result *nodered.ImportResult) {
	carry := func(id string, nodes map[string]*engine.Node) {
		s.keepSecrets(nodes)
		s.engine.CarrySecrets(id, nodes)
	}
	carry(engine.SharedFlowID, result.Shared)
	for _, f := range result.Flows {
		carry(f.ID, f.Nodes)
	}
	for _, sf := range result.Subflows {
		carry(sf.ID, sf.Nodes)
	}
}

// adminDeploy starts or stops the flows of an admin import: a disabled tab
// stops, the others run. deploymentType is Node-RED's: full restarts every
// flow, flows only the changed ones, nodes only the changed nodes of them.
// The first failure is returned; the other flows are still handled.
func (s *server) adminDeploy(result *nodered.ImportResult, changed map[string]bool, deploymentType string, by engine.DeployOption) error {
	var first error
	for _, flow := range result.Flows {
		var err error
		switch {
		case result.Stopped[flow.ID]:
			if s.engine.IsDeployed(flow.ID) {
				err = s.engine.Undeploy(flow.ID)
			}
		case deploymentType == "full":
			err = s.engine.DeployFlowMode(flow.ID, engine.DeployFull, by)
		case !changed[flow.ID] && s.engine.IsDeployed(flow.ID):
			// unchanged and running: nothing to do
		case deploymentType == "nodes":
			err = s.engine.DeployFlowMode(flow.ID, engine.DeployNodes, by)
		default:
			err = s.engine.DeployFlowMode(flow.ID, engine.DeployFull, by)
		}
		if err != nil && first == nil {
			first = fmt.Errorf("flow %s: %w", flow.ID, err)
		}
	}
	return first
}

// writeDeployError answers a failed deploy of an admin request; the
// configuration is saved, but a flow does not run.
func writeDeployError(w http.ResponseWriter, err error) {
	if statusForError(err) == http.StatusInternalServerError {
		slog.Error("admin API deploy failed", "err", err)
		writeAdminError(w, http.StatusBadRequest, "deploy_failed", "the flows were saved, but a deploy failed")
		return
	}
	writeAdminError(w, http.StatusBadRequest, "deploy_failed", err.Error())
}

// deploymentTypes are the values of the Node-RED-Deployment-Type header.
var deploymentTypes = map[string]bool{"full": true, "nodes": true, "flows": true, "reload": true}

// handleAdminPostFlows answers POST /flows: the body (a flows.json array,
// or {flows, rev} with Node-RED-API-Version v2) replaces the whole
// configuration, then the flows deploy as Node-RED-Deployment-Type says.
// A rev that is not the current one is 409 version_mismatch. Flows and
// subflows missing from the body are deleted. "reload" restarts the
// running flows and ignores the body.
func (s *server) handleAdminPostFlows(w http.ResponseWriter, r *http.Request) {
	s.adminMu.Lock()
	defer s.adminMu.Unlock()

	deploymentType := strings.ToLower(strings.TrimSpace(r.Header.Get("Node-RED-Deployment-Type")))
	if deploymentType == "" {
		deploymentType = "full"
	}
	if !deploymentTypes[deploymentType] {
		writeAdminError(w, http.StatusBadRequest, "invalid_request", "Node-RED-Deployment-Type must be full, nodes, flows or reload")
		return
	}
	v2 := adminAPIVersion(r) == "v2"
	respond := func() {
		if v2 {
			writeJSON(w, http.StatusOK, map[string]string{"rev": nodered.Revision(s.nodeREDConfig())})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
	if deploymentType == "reload" {
		for _, res := range s.engine.DeployFlows(false, engine.DeployFull, deployedBy(r)) {
			if res.Err != nil {
				writeDeployError(w, fmt.Errorf("flow %s: %w", res.FlowID, res.Err))
				return
			}
		}
		respond()
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeAdminError(w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	flowsJSON := body
	if trimmed := strings.TrimSpace(string(body)); strings.HasPrefix(trimmed, "{") {
		var envelope struct {
			Flows json.RawMessage `json:"flows"`
			Rev   string          `json:"rev"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil || len(envelope.Flows) == 0 {
			writeAdminError(w, http.StatusBadRequest, "invalid_request", "expected {flows, rev} or a flows array")
			return
		}
		if envelope.Rev != "" && envelope.Rev != nodered.Revision(s.nodeREDConfig()) {
			writeAdminError(w, http.StatusConflict, "version_mismatch", "the flows changed since they were read")
			return
		}
		flowsJSON = envelope.Flows
	}
	result, err := adminImport(flowsJSON)
	if err != nil {
		writeAdminError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	s.carrySecrets(result)
	if err := s.applyShared(result.Shared); err != nil {
		writeAdminEngineError(w, err)
		return
	}
	changed, err := s.applyResult(result, 1)
	if err != nil {
		writeAdminEngineError(w, err)
		return
	}
	// What the body no longer holds goes: flows first, so the subflows
	// they placed are free.
	keepFlows := map[string]bool{}
	for _, f := range result.Flows {
		keepFlows[f.ID] = true
	}
	for _, f := range s.engine.GetAllFlows() {
		if !keepFlows[f.ID] {
			if err := s.engine.DeleteFlow(f.ID); err != nil {
				writeAdminEngineError(w, err)
				return
			}
			s.notify.FlowDeleted(f.ID)
		}
	}
	keepSubflows := map[string]bool{}
	for _, sf := range result.Subflows {
		keepSubflows[sf.ID] = true
	}
	removedSubflow := false
	for _, sf := range s.engine.GetAllSubflows() {
		if !keepSubflows[sf.ID] {
			if err := s.engine.DeleteSubflow(sf.ID); err != nil {
				writeAdminEngineError(w, err)
				return
			}
			removedSubflow = true
		}
	}
	if removedSubflow {
		s.notify.SubflowsChanged()
	}

	mode := engine.DeployNodes
	if deploymentType == "full" {
		mode = engine.DeployFull
	}
	sharedErr := s.engine.DeployFlowMode(engine.SharedFlowID, mode, deployedBy(r))
	if err := s.adminDeploy(result, changed, deploymentType, deployedBy(r)); err != nil {
		writeDeployError(w, err)
		return
	}
	if sharedErr != nil {
		writeDeployError(w, sharedErr)
		return
	}
	respond()
}

// adminFlowID finds the Go-RED flow for a Node-RED flow ID.
func adminFlowID(id string) string { return nodered.AdminID(id) }

// handleAdminGetFlow answers GET /flow/:id with Node-RED's single-flow
// format {id, label, disabled, info, nodes, configs, subflows}; "global"
// gives the subflows and the shared config nodes. A browser
// navigating to the editor's /flow/:id gets the editor.
func (s *server) handleAdminGetFlow(w http.ResponseWriter, r *http.Request) {
	if wantsEditorPage(r) {
		s.web.ServeHTTP(w, r)
		return
	}
	id := r.PathValue("id")
	if id == "global" {
		subflows := s.engine.GetAllSubflows()
		sort.Slice(subflows, func(i, j int) bool { return subflows[i].ID < subflows[j].ID })
		set := map[string][]string{}
		for _, sf := range subflows {
			s.unmaskNodes(sf.Nodes, set)
		}
		shared := s.sharedNodes()
		s.unmaskNodes(nodesByID(shared), set)
		configs, raws := nodered.ExportAll(nil, nil, shared, nil), nodered.ExportAll(nil, subflows, nil, nil)
		nodered.MarkCredentials(configs, set)
		nodered.MarkCredentials(raws, set)
		writeJSON(w, http.StatusOK, map[string]any{"id": "global", "configs": configs, "subflows": raws})
		return
	}
	flow, err := s.engine.GetFlow(adminFlowID(id))
	if err != nil {
		writeAdminEngineError(w, err)
		return
	}
	set := map[string][]string{}
	s.unmaskNodes(flow.Nodes, set)
	used := s.engine.SubflowsUsedBy(flow.Nodes)
	raws := nodered.ExportAll([]*engine.Flow{flow}, used, nil, func(string) bool { return !s.engine.IsDeployed(flow.ID) })
	nodered.MarkCredentials(raws, set)

	out := map[string]any{"id": flow.ID, "nodes": []nodered.Raw{}, "configs": []nodered.Raw{}, "subflows": []nodered.Raw{}}
	subflowIDs := map[string]bool{}
	for _, sf := range used {
		subflowIDs[sf.ID] = true
	}
	var nodes, configs, subflowRaws []nodered.Raw
	for _, raw := range raws {
		z, _ := raw["z"].(string)
		_, hasWires := raw["wires"]
		switch {
		case raw["type"] == "tab":
			out["label"], out["disabled"], out["info"] = raw["label"], raw["disabled"], raw["info"]
		case raw["type"] == "subflow" || subflowIDs[z]:
			subflowRaws = append(subflowRaws, raw)
		case z == flow.ID && (hasWires || raw["type"] == "group"):
			nodes = append(nodes, raw)
		default:
			raw["z"] = flow.ID
			configs = append(configs, raw)
		}
	}
	if nodes != nil {
		out["nodes"] = nodes
	}
	if configs != nil {
		out["configs"] = configs
	}
	if subflowRaws != nil {
		out["subflows"] = subflowRaws
	}
	writeJSON(w, http.StatusOK, out)
}

// adminFlowBody is Node-RED's single-flow format.
type adminFlowBody struct {
	ID       string        `json:"id"`
	Label    string        `json:"label"`
	Disabled bool          `json:"disabled"`
	Info     string        `json:"info"`
	Nodes    []nodered.Raw `json:"nodes"`
	Configs  []nodered.Raw `json:"configs"`
	Subflows []nodered.Raw `json:"subflows"`
}

// importFlowBody turns a single-flow body into an import result for flow
// tabID: a tab, its nodes, configs and subflows as one flows.json.
func importFlowBody(w http.ResponseWriter, r *http.Request, tabID string) (*nodered.ImportResult, bool) {
	var body adminFlowBody
	if err := decodeJSON(w, r, &body); err != nil {
		writeAdminError(w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return nil, false
	}
	raws := []nodered.Raw{{"id": tabID, "type": "tab", "label": body.Label, "disabled": body.Disabled, "info": body.Info}}
	for _, n := range body.Nodes {
		n["z"] = tabID
		raws = append(raws, n)
	}
	for _, c := range body.Configs {
		c["z"] = tabID
		raws = append(raws, c)
	}
	raws = append(raws, body.Subflows...)
	data, err := json.Marshal(raws)
	if err != nil {
		writeAdminError(w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return nil, false
	}
	result, err := adminImport(data)
	if err != nil {
		writeAdminError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return nil, false
	}
	if len(result.Flows) != 1 {
		writeAdminError(w, http.StatusBadRequest, "invalid_request", "the body must hold one flow")
		return nil, false
	}
	return result, true
}

// newAdminFlowID makes an ID like Node-RED's: 16 hex digits.
func newAdminFlowID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// handleAdminAddFlow answers POST /flow: a new flow from the body (its id
// is ignored, as in Node-RED), deployed unless disabled; 200 {id}.
func (s *server) handleAdminAddFlow(w http.ResponseWriter, r *http.Request) {
	s.adminMu.Lock()
	defer s.adminMu.Unlock()
	result, ok := importFlowBody(w, r, newAdminFlowID())
	if !ok {
		return
	}
	order := 1
	for _, f := range s.engine.GetAllFlows() {
		if f.Order >= order {
			order = f.Order + 1
		}
	}
	changed, err := s.applyResult(result, order)
	if err != nil {
		writeAdminEngineError(w, err)
		return
	}
	if err := s.adminDeploy(result, changed, "full", deployedBy(r)); err != nil {
		writeDeployError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": result.Flows[0].ID})
}

// handleAdminPutFlow answers PUT /flow/:id: the flow is replaced by the
// body and redeployed (stopped if the body disables it); 200 {id}.
func (s *server) handleAdminPutFlow(w http.ResponseWriter, r *http.Request) {
	s.adminMu.Lock()
	defer s.adminMu.Unlock()
	id := adminFlowID(r.PathValue("id"))
	current, err := s.engine.GetFlow(id)
	if err != nil {
		writeAdminEngineError(w, err)
		return
	}
	result, ok := importFlowBody(w, r, id)
	if !ok {
		return
	}
	changed, err := s.applyResult(result, current.Order)
	if err != nil {
		writeAdminEngineError(w, err)
		return
	}
	if err := s.adminDeploy(result, changed, "full", deployedBy(r)); err != nil {
		writeDeployError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

// handleAdminDeleteFlow answers DELETE /flow/:id: 204.
func (s *server) handleAdminDeleteFlow(w http.ResponseWriter, r *http.Request) {
	s.adminMu.Lock()
	defer s.adminMu.Unlock()
	id := adminFlowID(r.PathValue("id"))
	if err := s.engine.DeleteFlow(id); err != nil {
		writeAdminEngineError(w, err)
		return
	}
	if err := s.areas.Set(id, ""); err != nil {
		slog.Error("the area of a deleted flow is still there", "flow", id, "err", err)
	}
	s.notify.FlowDeleted(id)
	w.WriteHeader(http.StatusNoContent)
}

// adminModule is the module every Go-RED node type belongs to in GET /nodes.
const adminModule = "go-red"

// nodeSets lists the node types as Node-RED's node sets, one per type.
func (s *server) nodeSets() []map[string]any {
	types := s.registry.GetAllNodes()
	sort.Slice(types, func(i, j int) bool { return types[i].Type < types[j].Type })
	sets := make([]map[string]any, 0, len(types))
	for _, meta := range types {
		sets = append(sets, map[string]any{
			"id":      adminModule + "/" + meta.Type,
			"name":    meta.Type,
			"types":   []string{meta.Type},
			"enabled": !meta.Blocked,
			"local":   false,
			"user":    false,
			"module":  adminModule,
			"version": version,
		})
	}
	return sets
}

// handleAdminGetNodes answers GET /nodes with the node sets (JSON only;
// Go-RED's editor does not load Node-RED's node HTML).
func (s *server) handleAdminGetNodes(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.nodeSets())
}

// handleAdminGetModule answers GET /nodes/:module and
// GET /nodes/:module/:set.
func (s *server) handleAdminGetModule(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("module") != adminModule {
		writeAdminError(w, http.StatusNotFound, "not_found", "unknown module")
		return
	}
	sets := s.nodeSets()
	if set := r.PathValue("set"); set != "" {
		for _, entry := range sets {
			if entry["name"] == set {
				writeJSON(w, http.StatusOK, entry)
				return
			}
		}
		writeAdminError(w, http.StatusNotFound, "not_found", "unknown node set")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": adminModule, "version": version, "local": false, "user": false, "nodes": sets})
}

// handleAdminNodesNotSupported answers the module install, enable and
// remove calls: Go-RED's nodes are built in.
func (s *server) handleAdminNodesNotSupported(w http.ResponseWriter, r *http.Request) {
	writeAdminError(w, http.StatusBadRequest, "not_supported", "Go-RED's nodes are built in; modules cannot be installed, enabled or removed")
}

// handleAdminSettings answers GET /settings with what Node-RED clients
// read from it: the version, the context stores and the logged-in user.
func (s *server) handleAdminSettings(w http.ResponseWriter, r *http.Request) {
	settings := map[string]any{
		"httpNodeRoot": "/",
		"version":      version,
		"context": map[string]any{
			"default": s.engine.DefaultContextStore(),
			"stores":  s.engine.ContextStoreNames(),
		},
		"flowEncryptionType": "user",
	}
	if id, ok := identityOf(r); ok && id.Username != "" {
		settings["user"] = map[string]any{"username": id.Username, "permissions": string(id.Permission)}
	}
	writeJSON(w, http.StatusOK, settings)
}
