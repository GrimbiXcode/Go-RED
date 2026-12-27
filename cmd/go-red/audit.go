package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/engine"
	"github.com/GrimbiXcode/Go-RED/internal/fleet"
	"github.com/GrimbiXcode/Go-RED/internal/instance"
)

// AuditConfig says how the log of who did what is kept:
//
//	audit:
//	  days: 365    # 0 keeps it for good
//	  log: true    # write the entries to the server's log too
type AuditConfig struct {
	Days int  `yaml:"days"`
	Log  bool `yaml:"log"`
}

// refusedPerMinute is how many refused requests and failed logins of one
// client get an entry, so nobody can fill the log.
const refusedPerMinute = 30

// notAudited marks a route in auditActions that changes nothing, or whose
// handler makes the entry itself.
const notAudited = ""

// auditActions names what the routes do that are not only read. A test
// checks that every such route is here.
var auditActions = map[string]string{
	"POST /api/flows":                              "flow.create",
	"POST /api/flows/import":                       "flow.import",
	"PUT /api/flows/{id}":                          "flow.change",
	"DELETE /api/flows/{id}":                       "flow.delete",
	"POST /api/flows/{id}/merge":                   notAudited, // saves nothing
	"POST /api/flows/{id}/deploy":                  "flow.deploy",
	"POST /api/flows/{id}/undeploy":                "flow.stop",
	"POST /api/flows/{id}/rollback":                "flow.rollback",
	"POST /api/deploy":                             "flow.deployAll",
	"POST /api/flows/{id}/nodes/{node}/shared":     "flow.shareNode",
	"DELETE /api/flows/{id}/nodes/{node}/shared":   "flow.unshareNode",
	"POST /api/flows/{id}/nodes/{node}/explore":    "flow.explore",
	"DELETE /api/flows/{id}/failed":                "message.deleteAll",
	"POST /api/flows/{id}/failed/resend":           "message.resendAll",
	"DELETE /api/flows/{id}/failed/{message}":      "message.delete",
	"POST /api/flows/{id}/failed/{message}/resend": "message.resend",
	"PUT /api/parameters":                          "parameter.change",
	"POST /api/parameters/apply":                   "parameter.apply",
	"POST /api/subflows":                           "subflow.create",
	"PUT /api/subflows/{id}":                       "subflow.change",
	"POST /api/subflows/{id}/merge":                notAudited, // saves nothing
	"DELETE /api/subflows/{id}":                    "subflow.delete",
	"POST /api/project/branches":                   "project.createBranch",
	"DELETE /api/project/branches/{name...}":       "project.deleteBranch",
	"POST /api/project/switch":                     "project.switch",
	"PUT /api/project/remote":                      "project.setRemote",
	"DELETE /api/project/remote":                   "project.removeRemote",
	"POST /api/project/fetch":                      notAudited, // changes no draft
	"POST /api/project/push":                       "project.push",
	"POST /api/project/merge":                      "project.merge",
	"POST /api/project/versions":                   "project.save",
	"POST /api/project/restore":                    "project.restore",
	"PUT /api/library/{kind}/{path...}":            "library.save",
	"DELETE /api/library/{kind}/{path...}":         "library.delete",
	"POST /api/points":                             "point.create",
	"PUT /api/points/{path...}":                    "point.change",
	"DELETE /api/points/{path...}":                 "point.delete",
	"POST /api/dashboards":                         "dashboard.create",
	"POST /api/dashboards/import":                  "dashboard.import",
	"PUT /api/dashboards/{id}":                     "dashboard.change",
	"DELETE /api/dashboards/{id}":                  "dashboard.delete",
	"POST /api/dashboards/{id}/commands":           "point.operate",
	"POST /api/dashboards/{id}/answers":            "dashboard.answer",
	"POST /api/dashboards/{id}/tiles":              "dashboard.addTile",
	"DELETE /api/dashboards/{id}/tiles/{tile}":     "dashboard.removeTile",
	"POST /flows":                                  "flow.replaceAll",
	"POST /flow":                                   "flow.create",
	"PUT /flow/{id}":                               "flow.change",
	"DELETE /flow/{id}":                            "flow.delete",
	"POST /nodes":                                  notAudited, // not supported
	"PUT /nodes/{module}":                          notAudited,
	"PUT /nodes/{module}/{set}":                    notAudited,
	"DELETE /nodes/{module}":                       notAudited,
	"DELETE /context/global/{key}":                 "context.delete",
	"DELETE /context/{scope}/{id}/{key}":           "context.delete",
	"POST /api/fleet/invitations":                  "fleet.invite",
	"DELETE /api/fleet/servers/{id}":               "fleet.remove",
	"POST " + fleet.JoinPath:                       "fleet.join",
	"POST /api/fleet/rollouts":                     "fleet.rollout",
	"POST /api/fleet/rollouts/{id}/{action}":       "fleet.rolloutAction",
	"POST /api/fleet/standby":                      "fleet.createStandby",
	"POST /api/fleet/standby/{id}/active":          "fleet.switchStandby",
	"DELETE /api/fleet/standby/{id}":               "fleet.deleteStandby",
	"PUT /api/hub":                                 "fleet.joinHub",
	"DELETE /api/hub":                              "fleet.leaveHub",
	"PUT /api/hub/access":                          "fleet.changeAccess",
	"POST /api/devices":                            "access.approveDevice",
	"PUT /api/devices/{id}":                        "access.changeDevice",
	"DELETE /api/devices/{id}":                     "access.revokeDevice",
	"POST /api/users":                              "access.createUser",
	"PUT /api/users/{name}":                        "access.changeUser",
	"DELETE /api/users/{name}":                     "access.deleteUser",
	"PUT /api/areas/{id}":                          "access.setArea",
	"POST /api/me/password":                        "access.setPassword",
	"POST /auth/device":                            notAudited, // shows a code; approving it counts
	"POST /auth/device/token":                      notAudited,
	"POST /auth/setup":                             notAudited, // auth.audit
	"POST /auth/token":                             notAudited, // auth.audit
	"POST /auth/revoke":                            notAudited, // auth.audit
	"POST " + oidcTokenPath:                        notAudited, // handleCallback made the entry
}

// severalFlows are the actions that can change more than one flow. Their
// entries list the flows that are different afterwards.
var severalFlows = []string{"flow.import", "flow.replaceAll", "flow.rollback", "project.switch", "project.createBranch", "project.merge", "project.restore"}

// auditNote is what a handler adds to the entry of its request.
type auditNote struct {
	target, name string
	details      map[string]any
	// nothing says that nothing changed, and there is nothing to log.
	nothing bool
	// denied says that the login does not allow it.
	denied bool
}

type auditKey struct{}

// noteOf is the note of a request, never nil.
func noteOf(r *http.Request) *auditNote {
	if n, ok := r.Context().Value(auditKey{}).(*auditNote); ok {
		return n
	}
	return &auditNote{}
}

// about says what the request was about, if the path does not.
func (n *auditNote) about(target, name string) { n.target, n.name = target, name }

func (n *auditNote) detail(key string, value any) {
	if n.details == nil {
		n.details = map[string]any{}
	}
	n.details[key] = value
}

// who fills in where a request comes from.
func who(r *http.Request) audit.Entry {
	e := audit.Entry{Address: clientKey(r), Via: audit.ViaOpen}
	if id, ok := identityOf(r); ok {
		e.User = id.Username
		switch {
		case id.Device != "":
			e.Via = audit.ViaDevice
		case id.Username != "":
			e.Via = audit.ViaLogin
		case id.Anonymous:
			e.Via = audit.ViaAnonymous
		default:
			e.Via = audit.ViaToken
		}
	}
	return e
}

// statusWriter remembers how a request was answered.
type statusWriter struct {
	http.ResponseWriter
	status int
	// refusal is the start of the body of an error.
	refusal bytes.Buffer
}

const maxRefusal = 1000

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.status >= 400 && w.refusal.Len() < maxRefusal {
		w.refusal.Write(p[:min(len(p), maxRefusal-w.refusal.Len())])
	}
	return w.ResponseWriter.Write(p)
}

// Unwrap lets http.ResponseController reach the connection.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// reason is the message of the error the request was answered with.
func (w *statusWriter) reason() string {
	var body struct{ Error, Message string }
	if json.Unmarshal(w.refusal.Bytes(), &body) != nil {
		return ""
	}
	if body.Message != "" {
		return body.Message
	}
	return body.Error
}

// audited makes the entry of every request to a route that does something.
// The entry is on disk before the client has the whole answer.
func (s *server) audited(pattern string, h http.HandlerFunc) http.HandlerFunc {
	action := auditActions[pattern]
	if s.audit == nil || action == notAudited {
		return h
	}
	kind, _, _ := strings.Cut(action, ".")
	return func(w http.ResponseWriter, r *http.Request) {
		note := &auditNote{}
		note.target = s.auditTarget(r)
		note.name = s.auditName(kind, note.target)
		var before map[string]flowState
		if slices.Contains(severalFlows, action) {
			before = s.flowStates()
		}
		answer := &statusWriter{ResponseWriter: w}
		h(answer, r.WithContext(context.WithValue(r.Context(), auditKey{}, note)))
		switch {
		case answer.status == http.StatusTooManyRequests, note.nothing && answer.status < 400:
			return
		case answer.status == http.StatusConflict && strings.HasSuffix(action, ".change"):
			return // the editor merges and saves again
		case note.denied && !s.auth.refusals.allow(clientKey(r)):
			return
		}
		e := who(r)
		e.Action, e.Target, e.Name, e.Result = action, note.target, note.name, audit.OK
		e.Details = note.details
		if e.Name == "" {
			e.Name = s.auditName(kind, e.Target)
		}
		if answer.status >= 400 {
			// What the handler noted did not happen.
			e.Result, e.Details = audit.Failed, map[string]any{"status": answer.status}
			if reason := answer.reason(); reason != "" {
				e.Details["error"] = reason
			}
			if note.denied {
				e.Result, e.Details = audit.Denied, nil
			}
		} else if before != nil {
			if flows := changedFlows(before, s.flowStates()); len(flows) > 0 {
				note.detail("flows", flows)
				e.Details = note.details
			}
		}
		s.audit.Add(e)
	}
}

// auditTarget is the ID in the path of a request.
func (s *server) auditTarget(r *http.Request) string {
	if kind := r.PathValue("kind"); kind != "" {
		return kind + "/" + r.PathValue("path")
	}
	if key := r.PathValue("key"); key != "" {
		return strings.TrimPrefix(r.URL.Path, "/context/")
	}
	for _, name := range []string{"id", "path", "name"} {
		if v := r.PathValue(name); v != "" {
			return v
		}
	}
	return ""
}

func (s *server) auditName(kind, id string) string {
	if id == "" {
		return ""
	}
	switch kind {
	case "flow", "message":
		name, _ := s.engine.FlowName(id)
		return name
	case "subflow":
		if sf, err := s.engine.GetSubflow(id); err == nil {
			return sf.Name
		}
	case "dashboard":
		if s.dashboards != nil {
			if d, err := s.dashboards.Get(id); err == nil {
				return d.Name
			}
		}
	case "access":
		if s.auth != nil {
			for _, d := range s.auth.devices.List() {
				if d.ID == id {
					return d.Name
				}
			}
		}
	}
	return ""
}

// flowState tells whether a flow or subflow changed.
type flowState struct{ name, revision string }

func (s *server) flowStates() map[string]flowState {
	out := map[string]flowState{}
	for _, f := range s.engine.GetAllFlows() {
		out[f.ID] = flowState{f.Name, f.Revision()}
	}
	for _, sf := range s.engine.GetAllSubflows() {
		out[sf.ID] = flowState{sf.Name, sf.Revision()}
	}
	return out
}

type changedFlow struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Change string `json:"change"` // added, removed or changed
}

// maxChangedFlows keeps an entry small.
const maxChangedFlows = 100

func changedFlows(before, after map[string]flowState) []changedFlow {
	var out []changedFlow
	for id, now := range after {
		if was, ok := before[id]; !ok {
			out = append(out, changedFlow{id, now.name, "added"})
		} else if was != now {
			out = append(out, changedFlow{id, now.name, "changed"})
		}
	}
	for id, was := range before {
		if _, ok := after[id]; !ok {
			out = append(out, changedFlow{id, was.name, "removed"})
		}
	}
	slices.SortFunc(out, func(a, b changedFlow) int { return strings.Compare(a.Name+"\x00"+a.ID, b.Name+"\x00"+b.ID) })
	return out[:min(len(out), maxChangedFlows)]
}

// inject hands a message somebody sent from the editor to a node.
func (s *server) inject(r *http.Request, flowID, nodeID string, send func() error) error {
	e := who(r)
	e.Action, e.Target, e.Result = "message.inject", flowID, audit.OK
	e.Name, _ = s.engine.FlowName(flowID)
	e.Details = map[string]any{"node": nodeID}
	if flow, err := s.engine.GetFlow(flowID); err == nil && flow.Nodes[nodeID] != nil && flow.Nodes[nodeID].Name != "" {
		e.Details["nodeName"] = flow.Nodes[nodeID].Name
	}
	var err error
	if !s.mayDeploy(permissionOf(r), flowID) {
		e.Result, err = audit.Denied, errors.New("permission denied")
		if !s.auth.refusals.allow(e.Address) {
			return err
		}
	} else if err = send(); err != nil {
		e.Result = audit.Failed
		if statusForError(err) != http.StatusInternalServerError {
			e.Details["error"] = err.Error()
		}
	}
	s.audit.Add(e)
	return err
}

// refused makes the entry of a request that the login does not allow.
// Reading what one may not see gets none.
func (a *authenticator) refused(r *http.Request, id identity) {
	if readOnlyMethod(r.Method) || id.Anonymous || !a.refusals.allow(clientKey(r)) {
		return
	}
	e := who(r.WithContext(context.WithValue(r.Context(), identityKey{}, id)))
	e.Action, e.Target, e.Result = "access.denied", r.Method+" "+r.URL.Path, audit.Denied
	a.audit.Add(e)
}

// loggedIn makes the entry of a login, a failed one or a logout.
func (a *authenticator) loggedIn(r *http.Request, action, user string, result audit.Result, details map[string]any) {
	if result != audit.OK && !a.refusals.allow(clientKey(r)) {
		return
	}
	a.audit.Add(audit.Entry{User: user, Via: audit.ViaLogin, Address: clientKey(r), Action: "access." + action, Result: result, Details: details})
}

// loggedOut makes the entry of whoever gives up a valid token.
func (a *authenticator) loggedOut(r *http.Request, token string) {
	with := r.Clone(r.Context())
	with.Header.Set("Authorization", "Bearer "+token)
	id, ok := a.identify(with)
	if token == "" || !ok || id.Username == "" {
		return
	}
	e := who(r.WithContext(context.WithValue(r.Context(), identityKey{}, id)))
	e.Action, e.Result = "access.logout", audit.OK
	a.audit.Add(e)
}

// failedLogin does not repeat a name that no user has: people type their
// password into the wrong field.
func (a *authenticator) failedLogin(r *http.Request, username string) {
	var details map[string]any
	if !a.users.Load().Has(username) {
		username, details = "", map[string]any{"error": "unknown user name"}
	}
	a.loggedIn(r, "login", username, audit.Failed, details)
}

// auditServer makes an entry of the server itself.
func auditServer(log *audit.Log, action string, details map[string]any) {
	log.Add(audit.Entry{Via: audit.ViaServer, Action: "server." + action, Result: audit.OK, Details: details})
}

func auditFilter(r *http.Request) (audit.Filter, error) {
	q := r.URL.Query()
	f := audit.Filter{User: q.Get("user"), Kind: q.Get("kind"), Target: q.Get("target"), Result: audit.Result(q.Get("result"))}
	for name, at := range map[string]*time.Time{"from": &f.From, "to": &f.To} {
		if v := q.Get(name); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return f, fmt.Errorf("%s must be an RFC 3339 time", name)
			}
			*at = t
		}
	}
	if v := q.Get("before"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return f, errors.New("before must be the id of an entry")
		}
		f.Before = n
	}
	return f, nil
}

const auditPage = 100

// handleAudit answers GET /api/audit.
func (s *server) handleAudit(w http.ResponseWriter, r *http.Request) {
	f, err := auditFilter(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.audit == nil {
		writeError(w, http.StatusServiceUnavailable, "there is no audit log; see the log of the server")
		return
	}
	entries, err := s.audit.List(r.Context(), f, auditPage+1)
	var users []string
	if err == nil {
		users, err = s.audit.Users(r.Context())
	}
	if err != nil {
		slog.Error("audit log could not be read", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	page := dto.AuditPage{Entries: []dto.AuditEntry{}, Users: users, More: len(entries) > auditPage}
	for _, e := range entries[:min(len(entries), auditPage)] {
		page.Entries = append(page.Entries, dto.AuditToWire(e))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, page)
}

// handleAuditExport answers GET /api/audit/export with all entries, the
// oldest first, as CSV or as one JSON object per line.
func (s *server) handleAuditExport(w http.ResponseWriter, r *http.Request) {
	f, err := auditFilter(r)
	format := r.URL.Query().Get("format")
	if err == nil && format != "" && format != "csv" && format != "jsonl" {
		err = errors.New("format must be csv or jsonl")
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.audit == nil {
		writeError(w, http.StatusServiceUnavailable, "there is no audit log; see the log of the server")
		return
	}
	here := instance.Current()
	var write func(audit.Entry) error
	finish := func() error { return nil }
	kind := "text/csv; charset=utf-8"
	if format == "jsonl" {
		kind = "application/x-ndjson"
		enc := json.NewEncoder(w)
		write = func(e audit.Entry) error {
			return enc.Encode(struct {
				Instance string `json:"instance"`
				dto.AuditEntry
			}{here.ID, dto.AuditToWire(e)})
		}
	} else {
		format = "csv"
		out := csv.NewWriter(w)
		header := []string{"instance", "instanceName", "id", "time", "user", "via", "address", "action", "target", "name", "result", "details"}
		first := true
		line := func(cells []string) error {
			if first {
				first = false
				if err := out.Write(header); err != nil {
					return err
				}
			}
			for i, c := range cells {
				cells[i] = plainCell(c)
			}
			return out.Write(cells)
		}
		write = func(e audit.Entry) error {
			details := ""
			if len(e.Details) > 0 {
				data, err := json.Marshal(e.Details)
				if err != nil {
					return err
				}
				details = string(data)
			}
			return line([]string{here.ID, here.Name, strconv.FormatInt(e.ID, 10), e.At.Format(time.RFC3339Nano), e.User, string(e.Via), e.Address, e.Action, e.Target, e.Name, string(e.Result), details})
		}
		finish = func() error {
			if first {
				if err := out.Write(header); err != nil {
					return err
				}
			}
			out.Flush()
			return out.Error()
		}
	}
	// Whoever takes the log away is part of it.
	e := who(r)
	e.Action, e.Result, e.Details = "audit.export", audit.OK, map[string]any{"format": format}
	s.audit.Add(e)

	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="go-red-audit-%s.%s"`, time.Now().UTC().Format("20060102-150405"), format))
	err = s.audit.Each(r.Context(), f, write)
	if err == nil {
		err = finish()
	}
	if err != nil && r.Context().Err() == nil {
		slog.Error("audit log could not be exported", "err", err)
		// The answer has begun; breaking it off is the only way to tell.
		panic(http.ErrAbortHandler)
	}
}

// plainCell keeps a spreadsheet from taking a name for a formula.
func plainCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// permissionDetails describes rights in an entry.
func permissionDetails(p adminauth.Permission) map[string]any {
	rights := map[string]any{}
	for _, id := range slices.Sorted(maps.Keys(p.Dashboards())) {
		rights[id] = map[bool]string{true: "operate", false: "view"}[p.CanOperate(id)]
	}
	return rights
}

// flowChange notes what a save changed in a flow, and that an autosave that
// changed nothing needs no entry.
func (n *auditNote) flowChange(before, after *engine.Flow) {
	n.about(after.ID, after.Name)
	n.details = audit.Changes(before, after)
	n.nothing = n.details == nil
}
