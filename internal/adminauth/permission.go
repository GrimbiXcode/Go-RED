package adminauth

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Permission is what a user, device or token may do: "*", or a
// comma-separated list of
//
//   - "read": look at everything,
//   - "develop", "develop:<area>": change drafts, of all flows or of those in
//     an area (areas.go); includes "read",
//   - "deploy", "deploy:<area>": decide what runs: deploy, stop, roll back,
//     and act on running flows; includes "read",
//   - "dashboard:<id>", "dashboard:<id>:operate": look at a dashboard or
//     operate it.
//
// ParsePermission returns it in one canonical form, so permissions can be
// compared. What each right opens is in cmd/go-red/rights.go.
//
// Node-RED's finer scopes (flows.read, nodes.write, ...) are not supported;
// a configuration naming one is rejected.
type Permission string

const (
	// PermissionNone grants nothing (no anonymous access).
	PermissionNone Permission = ""
	// PermissionRead allows reading everything, the editor included: GET
	// requests and the WebSocket.
	PermissionRead Permission = "read"
	// PermissionAll allows everything.
	PermissionAll Permission = "*"

	developRight    = "develop"
	deployRight     = "deploy"
	dashboardPrefix = "dashboard:"
	operateSuffix   = ":operate"
)

var dashboardID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// ValidDashboard reports whether id can be the ID of a dashboard.
func ValidDashboard(id string) bool { return dashboardID.MatchString(id) }

// FlowRight is a right for all flows, or for those in some areas.
type FlowRight struct {
	All   bool
	Areas []string // sorted; empty with All
}

// None reports whether the right is for no flow at all.
func (r FlowRight) None() bool { return !r.All && len(r.Areas) == 0 }

// Covers reports whether the right is for the flows of an area; "" are the
// flows in none, and what all flows share.
func (r FlowRight) Covers(area string) bool {
	return r.All || area != "" && slices.Contains(r.Areas, area)
}

func (r FlowRight) with(area string) FlowRight {
	if r.All || slices.Contains(r.Areas, area) {
		return r
	}
	areas := append(slices.Clone(r.Areas), area)
	slices.Sort(areas)
	return FlowRight{Areas: areas}
}

func (r FlowRight) both(other FlowRight) FlowRight {
	switch {
	case r.All:
		return other
	case other.All:
		return r
	}
	var out FlowRight
	for _, area := range r.Areas {
		if other.Covers(area) {
			out = out.with(area)
		}
	}
	return out
}

func (r FlowRight) items(name string) []string {
	if r.All {
		return []string{name}
	}
	out := make([]string, len(r.Areas))
	for i, area := range r.Areas {
		out[i] = name + ":" + area
	}
	return out
}

// grants is a permission taken apart.
type grants struct {
	all, read       bool
	develop, deploy FlowRight
	// dashboards says for each dashboard whether it may be operated.
	dashboards map[string]bool
}

func (g *grants) add(id string, operate bool) {
	if g.dashboards == nil {
		g.dashboards = map[string]bool{}
	}
	g.dashboards[id] = g.dashboards[id] || operate
}

func parseGrants(s string) (grants, error) {
	var g grants
	for _, item := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		switch item {
		case "*":
			g.all = true
			continue
		case string(PermissionRead):
			g.read = true
			continue
		case developRight:
			g.develop = FlowRight{All: true}
			continue
		case deployRight:
			g.deploy = FlowRight{All: true}
			continue
		}
		if name, area, ok := strings.Cut(item, ":"); ok && ValidArea(area) {
			if name == developRight {
				g.develop = g.develop.with(area)
				continue
			}
			if name == deployRight {
				g.deploy = g.deploy.with(area)
				continue
			}
		}
		id, ok := strings.CutPrefix(item, dashboardPrefix)
		id, operate := strings.CutSuffix(id, operateSuffix)
		if !ok || !ValidDashboard(id) {
			return grants{}, fmt.Errorf("unsupported permission %q (use \"*\", \"read\", \"develop\", \"develop:<area>\", \"deploy\", \"deploy:<area>\", \"dashboard:<id>\" or \"dashboard:<id>:operate\")", item)
		}
		g.add(id, operate)
	}
	return g, nil
}

func (g grants) permission() Permission {
	if g.all {
		return PermissionAll
	}
	items := append(g.develop.items(developRight), g.deploy.items(deployRight)...)
	if g.read && len(items) == 0 { // the others include it
		items = append(items, string(PermissionRead))
	}
	for _, id := range slices.Sorted(maps.Keys(g.dashboards)) {
		switch {
		case g.dashboards[id]:
			items = append(items, dashboardPrefix+id+operateSuffix)
		case !g.reads(): // reading includes looking at it
			items = append(items, dashboardPrefix+id)
		}
	}
	return Permission(strings.Join(items, ","))
}

func (g grants) reads() bool { return g.all || g.read || !g.develop.None() || !g.deploy.None() }

// grants takes p apart; one that is not valid grants nothing.
func (p Permission) grants() grants {
	g, err := parseGrants(string(p))
	if err != nil {
		return grants{}
	}
	return g
}

// CanWrite reports whether p allows everything.
func (p Permission) CanWrite() bool { return p == PermissionAll }

// CanRead reports whether p allows reading everything.
func (p Permission) CanRead() bool { return p.grants().reads() }

// Develop says whose drafts p allows to change.
func (p Permission) Develop() FlowRight {
	g := p.grants()
	return FlowRight{All: g.all || g.develop.All, Areas: g.develop.Areas}
}

// Deploy says for which flows p allows to decide what runs.
func (p Permission) Deploy() FlowRight {
	g := p.grants()
	return FlowRight{All: g.all || g.deploy.All, Areas: g.deploy.Areas}
}

// CanView reports whether p allows looking at a dashboard.
func (p Permission) CanView(dashboard string) bool {
	g := p.grants()
	_, listed := g.dashboards[dashboard]
	return g.reads() || listed
}

// CanOperate reports whether p allows operating a dashboard. "read" does
// not.
func (p Permission) CanOperate(dashboard string) bool {
	g := p.grants()
	return g.all || g.dashboards[dashboard]
}

// Dashboards returns the dashboards that p names, and whether each may be
// operated.
func (p Permission) Dashboards() map[string]bool { return p.grants().dashboards }

// ForDashboards is the permission for these dashboards, true for those that
// may be operated.
func ForDashboards(dashboards map[string]bool) Permission {
	return grants{dashboards: dashboards}.permission()
}

// Narrow returns what both p and scope allow, Node-RED's intersection of a
// user's permissions and the scope a client asks for.
func (p Permission) Narrow(scope Permission) Permission {
	a, b := p.grants(), scope.grants()
	if a.all {
		return b.permission()
	}
	if b.all {
		return a.permission()
	}
	out := grants{read: a.reads() && b.reads(), develop: a.develop.both(b.develop), deploy: a.deploy.both(b.deploy)}
	for _, ids := range []map[string]bool{a.dashboards, b.dashboards} {
		for id := range ids {
			if p.CanView(id) && scope.CanView(id) {
				out.add(id, p.CanOperate(id) && scope.CanOperate(id))
			}
		}
	}
	return out.permission()
}

// ParsePermission reads a permission as settings write it: a string or a
// list of them, which adds up.
func ParsePermission(v any) (Permission, error) {
	switch v := v.(type) {
	case nil:
		return PermissionNone, nil
	case string:
		g, err := parseGrants(v)
		if err != nil {
			return PermissionNone, err
		}
		return g.permission(), nil
	case []string:
		return ParsePermission(strings.Join(v, ","))
	case []any:
		items := make([]string, len(v))
		for i, item := range v {
			s, ok := item.(string)
			if !ok {
				return PermissionNone, fmt.Errorf("unsupported permission %v", item)
			}
			items[i] = s
		}
		return ParsePermission(items)
	}
	return PermissionNone, fmt.Errorf("unsupported permission %v", v)
}
