package adminauth

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Permission is what a user, device or token may do: "*", or a
// comma-separated list of "read", "dashboard:<id>" and
// "dashboard:<id>:operate". ParsePermission returns it in one canonical
// form, so permissions can be compared.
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

	dashboardPrefix = "dashboard:"
	operateSuffix   = ":operate"
)

var dashboardID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// grants is a permission taken apart.
type grants struct {
	all, read bool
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
		case "read":
			g.read = true
			continue
		}
		id, ok := strings.CutPrefix(item, dashboardPrefix)
		id, operate := strings.CutSuffix(id, operateSuffix)
		if !ok || !dashboardID.MatchString(id) {
			return grants{}, fmt.Errorf("unsupported permission %q (use \"*\", \"read\", \"dashboard:<id>\" or \"dashboard:<id>:operate\")", item)
		}
		g.add(id, operate)
	}
	return g, nil
}

func (g grants) permission() Permission {
	if g.all {
		return PermissionAll
	}
	var items []string
	if g.read {
		items = append(items, string(PermissionRead))
	}
	for _, id := range slices.Sorted(maps.Keys(g.dashboards)) {
		switch {
		case g.dashboards[id]:
			items = append(items, dashboardPrefix+id+operateSuffix)
		case !g.read: // reading includes looking at it
			items = append(items, dashboardPrefix+id)
		}
	}
	return Permission(strings.Join(items, ","))
}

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
func (p Permission) CanRead() bool {
	g := p.grants()
	return g.all || g.read
}

// CanView reports whether p allows looking at a dashboard.
func (p Permission) CanView(dashboard string) bool {
	g := p.grants()
	_, listed := g.dashboards[dashboard]
	return g.all || g.read || listed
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
	out := grants{read: a.read && b.read}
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
