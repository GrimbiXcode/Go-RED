package main

import (
	"errors"
	"log/slog"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
	"github.com/GrimbiXcode/Go-RED/internal/instance"
)

// Who may do what, and paired devices (docs/PROTOCOL.md, "Rights for
// dashboards" and "Devices"). A device shows a code, an administrator types
// it into the editor and picks the dashboards; the device fetches its token.

const (
	// pairingInterval is how often a waiting device asks, in seconds, and
	// pairingRate how many requests a minute a client address has for that,
	// enough for some devices behind one address.
	pairingInterval = 3
	pairingRate     = 120
	maxDeviceName   = 64
)

// permissionOf is what r may do; everything on a server without logins.
func permissionOf(r *http.Request) adminauth.Permission {
	if id, ok := identityOf(r); ok {
		return id.Permission
	}
	return adminauth.PermissionAll
}

// sameLogin reports whether the login of r still holds, with the same
// rights as when the request came.
func (s *server) sameLogin(r *http.Request) bool {
	was, ok := identityOf(r)
	if !ok {
		return !s.auth.guarded() // access was set up in the meantime
	}
	now, ok := s.auth.identify(r)
	return ok && now == was
}

func (s *server) handleMe(w http.ResponseWriter, r *http.Request) {
	id, _ := identityOf(r)
	may := permissionOf(r)
	out := dto.Access{User: id.Username, Device: id.Device != "", Anonymous: id.Anonymous, Editor: may.CanRead(), Edit: may.CanWrite(), Develop: flowRightToWire(may.Develop()), Deploy: flowRightToWire(may.Deploy()), Dashboards: []dto.DashboardRight{}}
	if id.Username != "" && id.Device == "" && s.auth.usersFile != "" && s.auth.users.Load() != nil && s.auth.users.Load().Has(id.Username) {
		out.MinPassword = adminauth.MinPasswordLength
	}
	if here := instance.Current(); may.CanRead() && here.ID != "" {
		out.Instance = &dto.Instance{ID: here.ID, Name: here.Name, Labels: here.Labels}
	}
	if s.dashboards != nil {
		for _, d := range s.dashboards.List() {
			if may.CanView(d.ID) {
				out.Dashboards = append(out.Dashboards, dto.DashboardRight{ID: d.ID, Name: d.Name, Operate: may.CanOperate(d.ID)})
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// hasDevices answers requests on a server where everybody may do everything.
func (s *server) hasDevices(w http.ResponseWriter) bool {
	if !s.auth.guarded() {
		writeError(w, http.StatusNotFound, "this server has no logins, so devices need no pairing")
		return false
	}
	return true
}

func writeDeviceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, adminauth.ErrCode), errors.Is(err, adminauth.ErrNoDevice):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, adminauth.ErrBusy):
		writeError(w, http.StatusTooManyRequests, err.Error())
	default:
		slog.Error("device request failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
	}
}

func (s *server) wireDevice(d adminauth.Device) dto.Device {
	out := dto.Device{ID: d.ID, Name: d.Name, Created: d.Created.Format(time.RFC3339), Dashboards: []dto.DashboardRight{}}
	if !d.LastSeen.IsZero() {
		out.LastSeen = d.LastSeen.Format(time.RFC3339)
	}
	if s.dashboards != nil {
		rights := d.Permission.Dashboards()
		for _, x := range s.dashboards.List() {
			if operate, ok := rights[x.ID]; ok {
				out.Dashboards = append(out.Dashboards, dto.DashboardRight{ID: x.ID, Name: x.Name, Operate: operate})
			}
		}
	}
	return out
}

func (s *server) handleListDevices(w http.ResponseWriter, _ *http.Request) {
	if !s.hasDevices(w) {
		return
	}
	out := []dto.Device{}
	for _, d := range s.auth.devices.List() {
		out = append(out, s.wireDevice(d))
	}
	writeJSON(w, http.StatusOK, out)
}

// decodeDevice reads name and rights of a device and answers the request if
// they cannot be used.
func (s *server) decodeDevice(w http.ResponseWriter, r *http.Request) (code, name string, p adminauth.Permission, ok bool) {
	if !s.hasDevices(w) || !s.hasDashboards(w) {
		return
	}
	var body dto.DeviceRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	name = cleanText(body.Name)
	if name == "" || utf8.RuneCountInString(name) > maxDeviceName {
		writeError(w, http.StatusBadRequest, "a name of at most 64 characters is required")
		return
	}
	// The log of commands and the flows only see the name.
	if users := s.auth.users.Load(); users != nil {
		if _, taken := users.Lookup(name); taken {
			writeError(w, http.StatusBadRequest, "a user has this name")
			return
		}
	}
	rights := map[string]bool{}
	for _, d := range body.Dashboards {
		if _, err := s.dashboards.Get(d.ID); err != nil {
			writeError(w, http.StatusBadRequest, "one of the dashboards does not exist")
			return
		}
		rights[d.ID] = rights[d.ID] || d.Operate
	}
	if len(rights) == 0 {
		writeError(w, http.StatusBadRequest, "at least one dashboard is required")
		return
	}
	return body.Code, name, adminauth.ForDashboards(rights), true
}

func (s *server) handleApproveDevice(w http.ResponseWriter, r *http.Request) {
	code, name, p, ok := s.decodeDevice(w, r)
	if !ok {
		return
	}
	d, err := s.auth.devices.Approve(code, name, p)
	if err != nil {
		writeDeviceError(w, err)
		return
	}
	noteOf(r).about(d.ID, d.Name)
	noteOf(r).detail("dashboards", permissionDetails(d.Permission))
	by, _ := identityOf(r)
	slog.Info("device paired", "device", d.ID, "name", d.Name, "permission", string(d.Permission), "by", by.Username)
	writeJSON(w, http.StatusCreated, s.wireDevice(d))
}

func (s *server) handleUpdateDevice(w http.ResponseWriter, r *http.Request) {
	_, name, p, ok := s.decodeDevice(w, r)
	if !ok {
		return
	}
	d, err := s.auth.devices.Update(r.PathValue("id"), name, p)
	if err != nil {
		writeDeviceError(w, err)
		return
	}
	s.checkLogins()
	noteOf(r).about(d.ID, d.Name)
	noteOf(r).detail("dashboards", permissionDetails(d.Permission))
	writeJSON(w, http.StatusOK, s.wireDevice(d))
}

func (s *server) handleRevokeDevice(w http.ResponseWriter, r *http.Request) {
	if !s.hasDevices(w) {
		return
	}
	if err := s.auth.devices.Revoke(r.PathValue("id")); err != nil {
		writeDeviceError(w, err)
		return
	}
	s.checkLogins()
	slog.Info("device revoked", "device", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) handleBeginPairing(w http.ResponseWriter, r *http.Request) {
	if !s.hasDevices(w) {
		return
	}
	code, secret, err := s.auth.devices.Begin(clientKey(r))
	if err != nil {
		writeDeviceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.PairingStart{Code: code, Secret: secret, ExpiresIn: int(adminauth.PairingTime.Seconds()), Interval: pairingInterval})
}

// handleCollectPairing answers with the token once the device is approved,
// and with 404 when the code ran out.
func (s *server) handleCollectPairing(w http.ResponseWriter, r *http.Request) {
	if !s.hasDevices(w) {
		return
	}
	var body dto.PairingRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	token, err := s.auth.devices.Collect(body.Secret)
	if err != nil {
		writeDeviceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.PairingResult{Token: token})
}
