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
}

// FleetFlow is a flow of a server; Status is running, draft or error.
type FleetFlow struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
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
