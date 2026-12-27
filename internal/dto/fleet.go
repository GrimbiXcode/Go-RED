package dto

// Fleet is what this server knows of others (GET /api/fleet). Times are
// RFC 3339.
type Fleet struct {
	// Logins is false on a server without logins, which cannot be a hub.
	Logins  bool          `json:"logins"`
	Servers []FleetServer `json:"servers"`
}

// FleetServer is a server that joined this one.
type FleetServer struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Labels    map[string]string `json:"labels"`
	Version   string            `json:"version"` // empty until it was connected
	Joined    string            `json:"joined"`
	InvitedBy string            `json:"invitedBy,omitempty"`
	Online    bool              `json:"online"`
	// Since is when it connected or, offline, was last there; empty if it
	// never was.
	Since string `json:"since,omitempty"`
	// Stopped says that it was shut down and did not just vanish.
	Stopped bool `json:"stopped"`
	// Twice says that two servers use the same identity.
	Twice bool `json:"twice"`
	// Status is the last one since this server started.
	Status *FleetStatus `json:"status,omitempty"`
}

// FleetStatus is how a server is.
type FleetStatus struct {
	Variant string `json:"variant"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Started string `json:"started"`
	// Ready is what its /api/ready answers.
	Ready  bool         `json:"ready"`
	Flows  []FleetFlow  `json:"flows"`
	Faults []FleetFault `json:"faults"`
	// Queued messages wait in queue nodes, Failed ones for somebody.
	Queued          int    `json:"queued"`
	Failed          int    `json:"failed"`
	CertificateEnds string `json:"certificateEnds,omitempty"`
	// Allow is what an administrator of the hub may look at there.
	Allow HubAccess `json:"allow"`
}

// FleetFlow is a flow of a server; Status is running, draft or error. Hash
// identifies what it runs, on servers that may be in a standby group.
type FleetFlow struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Hash   string `json:"hash,omitempty"`
}

// FleetFault is what a health node of a server says. Flow is an ID.
type FleetFault struct {
	Flow     string `json:"flow"`
	Node     string `json:"node"`
	Topic    string `json:"topic,omitempty"`
	Text     string `json:"text"`
	Critical bool   `json:"critical"`
	Since    string `json:"since"`
}

// FleetInvitation is a code for one server (POST /api/fleet/invitations).
type FleetInvitation struct {
	Code    string `json:"code"`
	Expires string `json:"expires"`
}

// HubLink is the connection of this server to its hub (GET /api/hub).
type HubLink struct {
	URL       string `json:"url"` // empty: no hub
	CA        string `json:"ca,omitempty"`
	Joined    string `json:"joined,omitempty"`
	Connected bool   `json:"connected"`
	// Since is when the connection began or ended.
	Since string `json:"since,omitempty"`
	// Problem is unreachable, untrusted, nohub, rejected or replaced.
	Problem string `json:"problem,omitempty"`
	// Allow is what the hub may do.
	Allow HubAccess `json:"allow"`
	// Rollout is the last one of the hub, if there was one.
	Rollout *RolloutState `json:"rollout,omitempty"`
}

// HubAccess is what a hub may do beside seeing the state of a server
// (PUT /api/hub/access). Nothing at first.
type HubAccess struct {
	Log bool `json:"log"`
	// Debug is the output of debug nodes and the errors of flows, which can
	// have parts of messages.
	Debug bool `json:"debug"`
	// Rollout lets it change flows and what runs.
	Rollout bool `json:"rollout"`
	// Standby lets it decide whether the flows run here (Standby).
	Standby bool `json:"standby"`
}

// Standby is whether this server runs its flows (GET /api/standby and the
// WebSocket event "standby").
type Standby struct {
	// Held says that the hub decides.
	Held   bool `json:"held"`
	Active bool `json:"active"`
	// Group is the name of the standby group, Holder that of its active
	// server.
	Group  string `json:"group,omitempty"`
	Holder string `json:"holder,omitempty"`
	// Reason why it is not active: reserve, hub (no answer) or orphan (the
	// group is gone).
	Reason string `json:"reason,omitempty"`
	Since  string `json:"since,omitempty"`
}

// StandbyGroup are servers of the fleet of which one runs its flows
// (GET /api/fleet/standby).
type StandbyGroup struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	By      string   `json:"by,omitempty"`
	Created string   `json:"created"`
	Servers []string `json:"servers"` // IDs
	// Seconds is how long the active server goes on without the hub,
	// Takeover when at the latest another one takes over.
	Seconds  int `json:"seconds"`
	Takeover int `json:"takeover"`
	// Holder is the active server since Since, or the last one if Lost.
	Holder string `json:"holder,omitempty"`
	Since  string `json:"since,omitempty"`
	Lost   bool   `json:"lost"`
	// Alone is a server that left the group and runs its flows by itself;
	// nobody takes over until somebody chooses a server.
	Alone string `json:"alone,omitempty"`
	// Wanted was chosen and takes over as soon as the other one stopped.
	Wanted string `json:"wanted,omitempty"`
}

// StandbyGroups answers GET /api/fleet/standby.
type StandbyGroups struct {
	Groups []StandbyGroup `json:"groups"`
}

// StandbyRequest makes a group (POST /api/fleet/standby). Active runs its
// flows first; Seconds is 30 if it is missing.
type StandbyRequest struct {
	Name    string   `json:"name"`
	Servers []string `json:"servers"`
	Active  string   `json:"active"`
	Seconds int      `json:"seconds,omitempty"`
}

// StandbySwitch chooses the next active server
// (POST /api/fleet/standby/{id}/active).
type StandbySwitch struct {
	Server string `json:"server"`
}

// RolloutState is how a rollout goes on a server. State is loading, trial,
// done, refused, undone or stuck; the hub also has waiting, sent, skipped and
// gone. Reason is denied, content, changed, missing, failed, trouble, hub,
// crash, asked or later.
type RolloutState struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	Text   string `json:"text,omitempty"`
	Since  string `json:"since,omitempty"`
}

// RolloutStage is a number of servers or a percentage of all.
type RolloutStage struct {
	Count   int `json:"count,omitempty"`
	Percent int `json:"percent,omitempty"`
}

// RolloutOptions are what a user chooses for a rollout.
type RolloutOptions struct {
	Name string `json:"name"`
	// Stages come one after the other, then all servers.
	Stages []RolloutStage `json:"stages"`
	// Minutes is how long each server watches itself before it keeps the
	// flows.
	Minutes int `json:"minutes"`
	// MaxErrors is how many errors the nodes of the flows may have in that
	// time, -1 any number.
	MaxErrors int `json:"maxErrors"`
	// Pause waits for a user after each stage, UndoAll undoes it on every
	// server if one fails, Overwrite replaces what was changed on a server.
	Pause     bool `json:"pause"`
	UndoAll   bool `json:"undoAll"`
	Overwrite bool `json:"overwrite"`
}

// RolloutRequest begins a rollout (POST /api/fleet/rollouts) of these flows
// to these servers: the drafts, or as they are in a version of the project.
type RolloutRequest struct {
	RolloutOptions
	Flows   []string `json:"flows"`
	Servers []string `json:"servers"`
	Version string   `json:"version,omitempty"`
}

// Rollout is one of GET /api/fleet/rollouts.
type Rollout struct {
	RolloutOptions
	ID         string        `json:"id"`
	By         string        `json:"by,omitempty"`
	ApprovedBy string        `json:"approvedBy,omitempty"`
	Created    string        `json:"created"`
	Flows      []RolloutFlow `json:"flows"`
	Version    string        `json:"version,omitempty"`
	// Secrets names nodes whose secrets do not travel.
	Secrets []string `json:"secrets"`
	// State is waiting (for an approval), running, paused, stopped, done,
	// undoing, undone or ended.
	State string `json:"state"`
	Since string `json:"since"`
	// Stage is the current one, from 0; Goal how many servers have the flows
	// at its end.
	Stage   int             `json:"stage"`
	Goal    int             `json:"goal"`
	Targets []RolloutTarget `json:"targets"`
	// Actions are what can be done now: approve, continue, retry, stop, undo
	// and end.
	Actions []string `json:"actions"`
}

// RolloutFlow is a flow of a rollout.
type RolloutFlow struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// RolloutTarget is a server of a rollout.
type RolloutTarget struct {
	RolloutState
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Rollouts answers GET /api/fleet/rollouts, newest first.
type Rollouts struct {
	// Approval says that a second person has to approve each.
	Approval bool      `json:"approval"`
	Rollouts []Rollout `json:"rollouts"`
}

// Types of a FleetWatchMessage.
const (
	WatchEntries = "entries"
	WatchAlive   = "alive" // at least every 10 s
	WatchEnd     = "end"   // the last one, with Reason
)

// FleetWatchMessage is what GET /api/fleet/servers/{id}/watch sends. The
// entries of the time before come first.
type FleetWatchMessage struct {
	Type  string         `json:"type"`
	Log   []LogEntry     `json:"log,omitempty"`
	Debug []DebugMessage `json:"debug,omitempty"`
	// Missed entries came too fast and are lost.
	Missed int `json:"missed,omitempty"`
	// Reason is denied, busy, gone (no such flow) or offline.
	Reason string `json:"reason,omitempty"`
}

// LogEntry is a line of the log of a server.
type LogEntry struct {
	ID    uint64 `json:"id"`
	Time  string `json:"time"`
	Level string `json:"level"` // DEBUG, INFO, WARN or ERROR
	Text  string `json:"text"`
	// Attributes are written as key=value.
	Attributes string `json:"attributes,omitempty"`
}

// HubRequest makes another server the hub of this one (PUT /api/hub). CA are
// certificates to trust beside those of the system, in PEM format.
type HubRequest struct {
	URL  string `json:"url"`
	Code string `json:"code"`
	CA   string `json:"ca,omitempty"`
}

// HubLeft answers DELETE /api/hub. Told is false if the hub could not be
// told and still lists this server.
type HubLeft struct {
	Told bool `json:"told"`
}
