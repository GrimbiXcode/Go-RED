// Package fleet lets one server (the hub) see how others are. The others
// connect to it, so that nothing has to be opened where they stand, and they
// run on without it. The hub looks; it sees the log and debug output, and rolls
// out flows, only where the server allows it.
package fleet

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/instance"
)

// Paths of the hub. Servers join with a code and then stay connected with
// their secret.
const (
	JoinPath    = "/api/fleet/join"
	ConnectPath = "/api/fleet/connect"
	// ContentPath has the flows of ?rollout=, for servers they are meant for.
	ContentPath = "/api/fleet/content"
)

// protocol is the version of the messages. Fields and types of messages are
// only added; unknown ones are ignored.
const protocol = 1

const (
	typeReport = "report"
	typeLeave  = "leave"
	// The hub sends watch and unwatch; the server answers with parts of the
	// feed and says when it ends.
	typeWatch   = "watch"
	typeUnwatch = "unwatch"
	typeFeed    = "feed"
	typeEnd     = "end"
	// The hub sends rollout and undo; the server reports how it goes.
	typeRollout = "rollout"
	typeUndo    = "undo"
	// A server of a standby group asks whether its flows may run; the hub
	// answers.
	typeDuty  = "duty"
	typeLease = "lease"

	// closeReplaced tells a server that another connection has its secret.
	closeReplaced = 4001
	// closeRemoved tells it that it is not in the fleet any more.
	closeRemoved = 4002

	maxMessage   = 1 << 20
	maxRequest   = 64 << 10 // from the hub
	writeTimeout = 10 * time.Second
	// A connection without a sign of life for silence is dead. The hub asks
	// for one every pingInterval.
	pingInterval = 15 * time.Second
	silence      = 3 * pingInterval

	// What a report has at most.
	maxFlows  = 1000
	maxFaults = 100
)

// message is what a server and its hub send.
type message struct {
	Type     string             `json:"type"`
	Protocol int                `json:"protocol,omitempty"`
	Instance *instance.Identity `json:"instance,omitempty"`
	Status   *Status            `json:"status,omitempty"`

	// ID is the number the hub gave a watch, or the rollout to undo.
	ID      string            `json:"id,omitempty"`
	Rollout *Offer            `json:"rollout,omitempty"`
	Watch   *Watch            `json:"watch,omitempty"`
	Entries []json.RawMessage `json:"entries,omitempty"`
	Missed  int               `json:"missed,omitempty"`
	Reason  string            `json:"reason,omitempty"`

	Duty  *dutyAsk `json:"duty,omitempty"`
	Lease *lease   `json:"lease,omitempty"`
}

// joinRequest is the body of a POST to JoinPath. The server chose Secret, so
// that it can repeat a request whose answer got lost.
type joinRequest struct {
	Protocol int               `json:"protocol"`
	Code     string            `json:"code"`
	Secret   string            `json:"secret"`
	Instance instance.Identity `json:"instance"`
}

// Status is how a server is.
type Status struct {
	Version string    `json:"version"`
	Variant string    `json:"variant"`
	OS      string    `json:"os"`
	Arch    string    `json:"arch"`
	Started time.Time `json:"started"`
	// Ready is what its /api/ready answers.
	Ready  bool    `json:"ready"`
	Flows  []Flow  `json:"flows"`
	Faults []Fault `json:"faults"`
	// Queued messages wait on disk in queue nodes, Failed ones for somebody.
	Queued int `json:"queued"`
	Failed int `json:"failed"`
	// CertificateEnds is when the first of its certificates ends.
	CertificateEnds time.Time `json:"certificateEnds,omitzero"`
	// Allow is what the hub may do beside that.
	Allow Access `json:"allow"`
	// Rollout is the last one of the hub, nil without.
	Rollout *RolloutState `json:"rollout,omitempty"`
}

// Flow is a flow of a server.
type Flow struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"` // running, draft or error
	// Hash identifies what it runs, for servers that may be in a standby
	// group: they have to run the same.
	Hash string `json:"hash,omitempty"`
}

// Fault is what a health node says.
type Fault struct {
	Flow     string    `json:"flow"` // ID
	Node     string    `json:"node"` // name or ID
	Topic    string    `json:"topic,omitempty"`
	Text     string    `json:"text"`
	Critical bool      `json:"critical"`
	Since    time.Time `json:"since"`
}

func randomSecret() string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // never fails (crypto/rand)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func hash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
