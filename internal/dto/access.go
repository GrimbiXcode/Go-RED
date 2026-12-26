package dto

// DashboardRight is a dashboard somebody may look at.
type DashboardRight struct {
	ID string `json:"id"`
	// Name is only there in answers.
	Name    string `json:"name,omitempty"`
	Operate bool   `json:"operate"`
}

// Access says who a request comes from and what it may do (GET /api/me).
// Pages use it to hide what would be refused; the server decides.
type Access struct {
	// User is the user or device; empty without a login.
	User   string `json:"user,omitempty"`
	Device bool   `json:"device,omitempty"`
	// Anonymous says that the server knows logins but the request has none.
	Anonymous bool `json:"anonymous,omitempty"`
	// Editor allows opening the editor, Edit everything.
	Editor bool `json:"editor"`
	Edit   bool `json:"edit"`
	// Develop is the right to change drafts, Deploy the right to decide what
	// runs. Both for all flows are needed for what acts at once, such as
	// points and dashboards.
	Develop FlowRight `json:"develop"`
	Deploy  FlowRight `json:"deploy"`
	// MinPassword is the least number of characters of a new password;
	// missing if the user cannot change it here.
	MinPassword int              `json:"minPassword,omitempty"`
	Dashboards  []DashboardRight `json:"dashboards"`
	// Instance is only there for those who may open the editor.
	Instance *Instance `json:"instance,omitempty"`
}

// FlowRight is a right for all flows, or for those in some areas.
type FlowRight struct {
	All   bool     `json:"all"`
	Areas []string `json:"areas,omitempty"`
}

// Rights are what a user may do. Developing and deploying include reading.
type Rights struct {
	Admin      bool             `json:"admin"`
	Read       bool             `json:"read"`
	Develop    FlowRight        `json:"develop"`
	Deploy     FlowRight        `json:"deploy"`
	Dashboards []DashboardRight `json:"dashboards"`
}

// User is somebody who can log in with a password.
type User struct {
	Username string `json:"username"`
	Rights   Rights `json:"rights"`
}

// Users answers GET /api/users.
type Users struct {
	// Editable is false for the users of the configuration file.
	Editable bool   `json:"editable"`
	Users    []User `json:"users"`
	// MinPassword is the least number of characters of a password.
	MinPassword int `json:"minPassword"`
}

// UserRequest creates a user (POST /api/users) or changes the rights, the
// password or both (PUT /api/users/{name}, without Username).
type UserRequest struct {
	Username string  `json:"username,omitempty"`
	Password string  `json:"password,omitempty"`
	Rights   *Rights `json:"rights,omitempty"`
}

// PasswordRequest is the body of POST /api/me/password.
type PasswordRequest struct {
	Current  string `json:"current"`
	Password string `json:"password"`
}

// Areas says which area each flow is in (GET /api/areas); flows in none are
// missing.
type Areas struct {
	Flows map[string]string `json:"flows"`
}

// AreaRequest is the body of PUT /api/areas/{id}; empty for none.
type AreaRequest struct {
	Area string `json:"area"`
}

// SetupState says whether the server still lacks access protection.
type SetupState string

const (
	// SetupNone: there is a token or a user, or the administrator wants none.
	SetupNone SetupState = "none"
	// SetupOpen: only this computer reaches the server, and it needs no login.
	SetupOpen SetupState = "open"
	// SetupRequired: locked until the first user is created with the code
	// from the server's log.
	SetupRequired SetupState = "required"
)

// SetupInfo is the answer of GET /auth/setup.
type SetupInfo struct {
	State SetupState `json:"state"`
	// MinPassword is the least number of characters of a password.
	MinPassword int `json:"minPassword"`
	// OpensNetwork says that other computers reach the server from its next
	// start once it has a user.
	OpensNetwork bool `json:"opensNetwork,omitempty"`
}

// SetupRequest is the body of POST /auth/setup, which creates the first
// user. Code is needed in the state "required".
type SetupRequest struct {
	Code     string `json:"code,omitempty"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// Device is a paired device (GET /api/devices).
type Device struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Created  string `json:"created"`
	LastSeen string `json:"lastSeen,omitempty"`
	// Dashboards may name some that do not exist any more.
	Dashboards []DashboardRight `json:"dashboards"`
}

// DeviceRequest approves the device that shows Code (POST /api/devices) or
// changes one (PUT /api/devices/{id}, without Code).
type DeviceRequest struct {
	Code       string           `json:"code,omitempty"`
	Name       string           `json:"name"`
	Dashboards []DashboardRight `json:"dashboards"`
}

// PairingStart answers POST /auth/device.
type PairingStart struct {
	// Code is shown on the device, Secret stays there.
	Code   string `json:"code"`
	Secret string `json:"secret"`
	// ExpiresIn and Interval, how often to ask, are seconds.
	ExpiresIn int `json:"expiresIn"`
	Interval  int `json:"interval"`
}

// PairingRequest asks whether the device was approved
// (POST /auth/device/token).
type PairingRequest struct {
	Secret string `json:"secret"`
}

// PairingResult answers it; Token is empty while the device waits.
type PairingResult struct {
	Token string `json:"token,omitempty"`
}

// Instance is which server this is.
type Instance struct {
	ID     string            `json:"id"`
	Name   string            `json:"name,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
}
