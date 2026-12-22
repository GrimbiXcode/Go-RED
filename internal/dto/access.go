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
	// Editor allows opening the editor, Edit changing things.
	Editor     bool             `json:"editor"`
	Edit       bool             `json:"edit"`
	Dashboards []DashboardRight `json:"dashboards"`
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
