package dto

import (
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/audit"
)

// AuditEntry is one thing that somebody did (GET /api/audit).
type AuditEntry struct {
	ID   int64  `json:"id"`
	Time string `json:"time"`
	// User is empty if nobody had to say who they are.
	User string `json:"user,omitempty"`
	// Via is login, device, token, anonymous, open or server.
	Via     string `json:"via"`
	Address string `json:"address,omitempty"`
	// Action is "<kind>.<verb>", e.g. "flow.deploy".
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
	Name   string `json:"name,omitempty"`
	// Result is ok, failed or denied.
	Result  string         `json:"result"`
	Details map[string]any `json:"details,omitempty"`
}

// AuditPage is a part of the log, the newest entry first.
type AuditPage struct {
	Entries []AuditEntry `json:"entries"`
	// More says that there are older entries (query parameter before).
	More bool `json:"more"`
	// Users are all names in the log.
	Users []string `json:"users"`
}

// AuditToWire converts an entry.
func AuditToWire(e audit.Entry) AuditEntry {
	return AuditEntry{ID: e.ID, Time: e.At.UTC().Format(time.RFC3339Nano), User: e.User, Via: string(e.Via), Address: e.Address,
		Action: e.Action, Target: e.Target, Name: e.Name, Result: string(e.Result), Details: e.Details}
}
