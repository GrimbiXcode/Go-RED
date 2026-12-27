package main

import (
	"net/http"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/fleet"
	"github.com/GrimbiXcode/Go-RED/internal/nodered"
)

// What a login needs for each route that does something. Two rights split
// the work: "develop" changes drafts, "deploy" decides what runs. What acts
// at once, without a deploy in between, needs both. Subflows, shared config
// nodes, points and dashboards belong to all flows, so a right for one area
// is not enough for them.
//
// Reading, and what somebody with rights for single dashboards may do, is
// decided before (allowed in auth.go).

// rule reports whether p allows a request to a route.
type rule func(s *server, p adminauth.Permission, r *http.Request) bool

func anybody(*server, adminauth.Permission, *http.Request) bool { return true }

func administrator(_ *server, p adminauth.Permission, _ *http.Request) bool { return p.CanWrite() }

func developer(_ *server, p adminauth.Permission, _ *http.Request) bool { return !p.Develop().None() }

func developerOfAll(_ *server, p adminauth.Permission, _ *http.Request) bool { return p.Develop().All }

func developerOfFlow(s *server, p adminauth.Permission, r *http.Request) bool {
	return s.mayDevelop(p, r.PathValue("id"))
}

func deployer(_ *server, p adminauth.Permission, _ *http.Request) bool { return !p.Deploy().None() }

func deployerOfAll(_ *server, p adminauth.Permission, _ *http.Request) bool { return p.Deploy().All }

func deployerOfFlow(s *server, p adminauth.Permission, r *http.Request) bool {
	return s.mayDeploy(p, r.PathValue("id"))
}

// publisher is for what changes for everybody at once.
func publisher(_ *server, p adminauth.Permission, _ *http.Request) bool { return mayPublish(p) }

func operator(_ *server, p adminauth.Permission, r *http.Request) bool {
	return p.CanOperate(r.PathValue("id"))
}

func either(a, b rule) rule {
	return func(s *server, p adminauth.Permission, r *http.Request) bool { return a(s, p, r) || b(s, p, r) }
}

func both(a, b rule) rule {
	return func(s *server, p adminauth.Permission, r *http.Request) bool { return a(s, p, r) && b(s, p, r) }
}

// rules has every route that is not a GET. One that is missing is for
// administrators only, and TestEveryRouteHasARule fails.
var rules = map[string]rule{
	"POST /api/flows":                              developer, // in an area of theirs (handleCreateFlow)
	"POST /api/flows/import":                       developerOfAll,
	"PUT /api/flows/{id}":                          developer,       // moving tabs is for all of them (handleUpdateFlow)
	"DELETE /api/flows/{id}":                       developerOfFlow, // a running one: handleDeleteFlow
	"POST /api/flows/{id}/merge":                   developerOfFlow,
	"POST /api/flows/{id}/deploy":                  deployerOfFlow,
	"POST /api/flows/{id}/undeploy":                deployerOfFlow,
	"POST /api/flows/{id}/rollback":                either(deployerOfFlow, developerOfFlow), // handleRollback
	"POST /api/deploy":                             deployer,                                // only flows of theirs (handleDeployAll)
	"POST /api/flows/{id}/nodes/{node}/shared":     developerOfAll,
	"DELETE /api/flows/{id}/nodes/{node}/shared":   developerOfAll,
	"POST /api/flows/{id}/nodes/{node}/explore":    both(developerOfFlow, deployerOfFlow), // connects with stored secrets
	"DELETE /api/flows/{id}/failed":                deployerOfFlow,
	"POST /api/flows/{id}/failed/resend":           deployerOfFlow,
	"DELETE /api/flows/{id}/failed/{message}":      deployerOfFlow,
	"POST /api/flows/{id}/failed/{message}/resend": deployerOfFlow,
	"PUT /api/parameters":                          administrator,
	"POST /api/parameters/apply":                   deployerOfAll,
	"POST /api/subflows":                           developerOfAll,
	"PUT /api/subflows/{id}":                       developerOfAll,
	"POST /api/subflows/{id}/merge":                developerOfAll,
	"DELETE /api/subflows/{id}":                    developerOfAll,
	"POST /api/project/branches":                   publisher, // may bring other points and dashboards
	"DELETE /api/project/branches/{name...}":       developerOfAll,
	"POST /api/project/switch":                     publisher,
	"PUT /api/project/remote":                      administrator,
	"DELETE /api/project/remote":                   administrator,
	"POST /api/project/fetch":                      developerOfAll,
	"POST /api/project/push":                       developerOfAll,
	"POST /api/project/merge":                      publisher,
	"POST /api/project/versions":                   either(developer, deployer),
	"POST /api/project/restore":                    developer, // what: handleRestoreVersion
	"PUT /api/library/{kind}/{path...}":            developer,
	"DELETE /api/library/{kind}/{path...}":         developer,
	"POST /api/points":                             developer, // never one that is there
	"PUT /api/points/{path...}":                    publisher,
	"DELETE /api/points/{path...}":                 publisher,
	"POST /api/dashboards":                         publisher,
	"POST /api/dashboards/import":                  publisher,
	"PUT /api/dashboards/{id}":                     publisher,
	"DELETE /api/dashboards/{id}":                  publisher,
	"POST /api/dashboards/{id}/commands":           operator,
	"POST /api/dashboards/{id}/answers":            operator,
	"POST /api/dashboards/{id}/tiles":              publisher,
	"DELETE /api/dashboards/{id}/tiles/{tile}":     publisher,
	"POST /flows":                                  publisher,
	"POST /flow":                                   publisher,
	"PUT /flow/{id}":                               publisher,
	"DELETE /flow/{id}":                            publisher,
	"POST /nodes":                                  administrator,
	"PUT /nodes/{module}":                          administrator,
	"PUT /nodes/{module}/{set}":                    administrator,
	"DELETE /nodes/{module}":                       administrator,
	"DELETE /context/global/{key}":                 deployerOfAll,
	"DELETE /context/{scope}/{id}/{key}":           deployerOfContext,
	"POST /api/fleet/invitations":                  administrator,
	"DELETE /api/fleet/servers/{id}":               administrator,
	"POST " + fleet.JoinPath:                       anybody, // with a code
	"POST /api/fleet/rollouts":                     administrator,
	"POST /api/fleet/rollouts/{id}/{action}":       administrator,
	"POST /api/fleet/standby":                      administrator,
	"POST /api/fleet/standby/{id}/active":          administrator,
	"DELETE /api/fleet/standby/{id}":               administrator,
	"PUT /api/hub":                                 administrator,
	"DELETE /api/hub":                              administrator,
	"PUT /api/hub/access":                          administrator,
	"POST /api/devices":                            administrator,
	"PUT /api/devices/{id}":                        administrator,
	"DELETE /api/devices/{id}":                     administrator,
	"POST /api/users":                              administrator,
	"PUT /api/users/{name}":                        administrator,
	"DELETE /api/users/{name}":                     administrator,
	"PUT /api/areas/{id}":                          administrator,
	"POST /api/me/password":                        anybody, // with a login (allowed)
	"POST /auth/device":                            anybody,
	"POST /auth/device/token":                      anybody,
	"POST /auth/setup":                             anybody,
	"POST /auth/token":                             anybody,
	"POST /auth/revoke":                            anybody,
	"POST " + oidcTokenPath:                        anybody,
}

// deployerOfContext: values of a flow or one of its nodes change what runs.
func deployerOfContext(s *server, p adminauth.Permission, r *http.Request) bool {
	if p.Deploy().All {
		return true
	}
	id := r.PathValue("id")
	if r.PathValue("scope") == string(engine.ContextScopeFlow) {
		return s.mayDeploy(p, nodered.AdminID(id))
	}
	for _, flow := range s.engine.GetAllFlows() {
		if flow.Nodes[id] != nil {
			return s.mayDeploy(p, flow.ID)
		}
	}
	return false
}

func (s *server) mayDevelop(p adminauth.Permission, flowID string) bool {
	return p.Develop().Covers(s.areas.Of(flowID))
}

func (s *server) mayDeploy(p adminauth.Permission, flowID string) bool {
	return p.Deploy().Covers(s.areas.Of(flowID))
}

func mayPublish(p adminauth.Permission) bool { return p.Develop().All && p.Deploy().All }

// permitted refuses what the login of a request does not allow on a route.
func (s *server) permitted(pattern string, h http.HandlerFunc) http.HandlerFunc {
	may, ok := rules[pattern]
	if !ok {
		may = administrator
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if !readOnlyMethod(r.Method) && !may(s, permissionOf(r), r) {
			s.deny(w, r)
			return
		}
		h(w, r)
	}
}

// deny answers a request that the login does not allow.
func (s *server) deny(w http.ResponseWriter, r *http.Request) {
	if note, ok := r.Context().Value(auditKey{}).(*auditNote); ok {
		note.denied = true
	} else if id, ok := identityOf(r); ok {
		s.auth.refused(r, id)
	}
	writeError(w, http.StatusForbidden, "permission denied")
}

func flowRightToWire(right adminauth.FlowRight) dto.FlowRight {
	return dto.FlowRight{All: right.All, Areas: right.Areas}
}

// handleListAreas answers GET /api/areas.
func (s *server) handleListAreas(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, dto.Areas{Flows: s.areas.All()})
}

// handleSetArea answers PUT /api/areas/{id}: a flow moves to another area.
func (s *server) handleSetArea(w http.ResponseWriter, r *http.Request) {
	var request dto.AreaRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if request.Area != "" && !adminauth.ValidArea(request.Area) {
		writeError(w, http.StatusBadRequest, "an area has 1 to 64 letters, digits, dashes and underscores")
		return
	}
	id := r.PathValue("id")
	name, ok := s.engine.FlowName(id)
	if !ok || id == engine.SharedFlowID {
		writeError(w, http.StatusNotFound, "flow not found")
		return
	}
	noteOf(r).about(id, name)
	if before := s.areas.Of(id); before != "" {
		noteOf(r).detail("from", before)
	}
	noteOf(r).detail("area", request.Area)
	if err := s.areas.Set(id, request.Area); err != nil {
		writeEngineError(w, err)
		return
	}
	s.notify.FlowChanged(id) // editors ask for the areas again
	writeJSON(w, http.StatusOK, dto.Areas{Flows: s.areas.All()})
}
