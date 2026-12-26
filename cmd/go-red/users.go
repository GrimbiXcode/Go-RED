package main

import (
	"errors"
	"log/slog"
	"net/http"
	"slices"

	"github.com/GrimbiXcode/Go-RED/internal/adminauth"
	"github.com/GrimbiXcode/Go-RED/internal/audit"
	"github.com/GrimbiXcode/Go-RED/internal/dto"
)

// The users in the data directory can be managed while the server runs;
// those of the configuration file (adminAuth) are only shown.

var (
	errUserThere   = errors.New("there is a user or a device with this name")
	errNoUser      = errors.New("there is no such user")
	errLastAdmin   = errors.New("one user has to stay an administrator")
	errUsersFixed  = errors.New("the users are in the configuration file of this server")
	errOldPassword = errors.New("the current password is wrong")
	errNoRights    = errors.New("the user needs at least one right")
)

// usersErrors are the errors the editor explains in its own words.
var usersErrors = []struct {
	err    error
	status int
	code   string
}{
	{errNoUser, http.StatusNotFound, "unknown"},
	{errUserThere, http.StatusConflict, "taken"},
	{errLastAdmin, http.StatusConflict, "lastAdmin"},
	{errUsersFixed, http.StatusConflict, "fixed"},
	{errOldPassword, http.StatusUnprocessableEntity, "oldPassword"},
	{errNoRights, http.StatusUnprocessableEntity, "noRights"},
	{adminauth.ErrUsername, http.StatusUnprocessableEntity, "username"},
	{adminauth.ErrPassword, http.StatusUnprocessableEntity, "password"},
}

func writeUsersError(w http.ResponseWriter, err error) {
	for _, e := range usersErrors {
		if errors.Is(err, e.err) {
			writeJSON(w, e.status, dto.ErrorResponse{Error: err.Error(), Code: e.code})
			return
		}
	}
	slog.Error("the users could not be changed", "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

// changeUsers replaces the users by what change makes of them, on disk first.
func (a *authenticator) changeUsers(change func([]adminauth.User) ([]adminauth.User, error)) error {
	if a == nil || a.usersFile == "" || a.users.Load() == nil {
		return errUsersFixed
	}
	a.usersMu.Lock()
	defer a.usersMu.Unlock()
	list, err := change(a.users.Load().List())
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(list, func(u adminauth.User) bool { return u.Permission.CanWrite() }) {
		return errLastAdmin
	}
	users, err := adminauth.NewUsers(list)
	if err != nil {
		return err
	}
	if err := adminauth.SaveUsers(a.usersFile, list); err != nil {
		return err
	}
	a.users.Store(users)
	return nil
}

// changeUser changes one user. Their logins end, except the one with the token
// keep, so that nobody goes on with an old password or old rights.
func (a *authenticator) changeUser(name, keep string, change func(*adminauth.User) error) error {
	err := a.changeUsers(func(list []adminauth.User) ([]adminauth.User, error) {
		i := slices.IndexFunc(list, func(u adminauth.User) bool { return u.Username == name })
		if i < 0 {
			return nil, errNoUser
		}
		return list, change(&list[i])
	})
	if err != nil {
		return err
	}
	return a.sessions.RevokeUserExcept(name, keep)
}

// rightsToPermission is the permission of what an administrator chose.
func rightsToPermission(rights dto.Rights) (adminauth.Permission, error) {
	if rights.Admin {
		return adminauth.PermissionAll, nil
	}
	valid, items := true, []string{}
	if rights.Read {
		items = append(items, "read")
	}
	add := func(name string, right dto.FlowRight) {
		if right.All {
			items = append(items, name)
			return
		}
		for _, area := range right.Areas {
			valid = valid && adminauth.ValidArea(area) // a list in one would grant more
			items = append(items, name+":"+area)
		}
	}
	add("develop", rights.Develop)
	add("deploy", rights.Deploy)
	for _, d := range rights.Dashboards {
		valid = valid && adminauth.ValidDashboard(d.ID)
		item := "dashboard:" + d.ID
		if d.Operate {
			item += ":operate"
		}
		items = append(items, item)
	}
	if !valid {
		return "", errors.New("invalid name")
	}
	p, err := adminauth.ParsePermission(items)
	if err == nil && p == adminauth.PermissionNone {
		err = errNoRights
	}
	return p, err
}

func rightsToWire(p adminauth.Permission) dto.Rights {
	out := dto.Rights{Admin: p.CanWrite(), Read: p.CanRead(), Develop: flowRightToWire(p.Develop()), Deploy: flowRightToWire(p.Deploy()), Dashboards: []dto.DashboardRight{}}
	rights := p.Dashboards()
	for id, operate := range rights {
		out.Dashboards = append(out.Dashboards, dto.DashboardRight{ID: id, Operate: operate})
	}
	slices.SortFunc(out.Dashboards, func(a, b dto.DashboardRight) int {
		if a.ID < b.ID {
			return -1
		}
		return 1
	})
	return out
}

// handleListUsers answers GET /api/users.
func (s *server) handleListUsers(w http.ResponseWriter, _ *http.Request) {
	out := dto.Users{Users: []dto.User{}, MinPassword: adminauth.MinPasswordLength}
	if s.auth != nil && s.auth.users.Load() != nil {
		out.Editable = s.auth.usersFile != ""
		for _, u := range s.auth.users.Load().List() {
			out.Users = append(out.Users, dto.User{Username: u.Username, Rights: rightsToWire(u.Permission)})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// decodeUser reads the body of a request about a user and answers it if it
// cannot be used.
func decodeUser(w http.ResponseWriter, r *http.Request) (body dto.UserRequest, p adminauth.Permission, ok bool) {
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return body, "", false
	}
	if body.Rights == nil {
		return body, "", true
	}
	p, err := rightsToPermission(*body.Rights)
	if errors.Is(err, errNoRights) {
		writeUsersError(w, err)
		return body, "", false
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid rights")
		return body, "", false
	}
	return body, p, true
}

// handleCreateUser answers POST /api/users.
func (s *server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	body, p, ok := decodeUser(w, r)
	if !ok {
		return
	}
	if body.Rights == nil {
		writeUsersError(w, errNoRights)
		return
	}
	user, err := adminauth.NewUser(body.Username, body.Password)
	if err == nil {
		user.Permission = p
		err = s.auth.changeUsers(func(list []adminauth.User) ([]adminauth.User, error) {
			taken := slices.ContainsFunc(list, func(u adminauth.User) bool { return u.Username == user.Username }) ||
				slices.ContainsFunc(s.auth.devices.List(), func(d adminauth.Device) bool { return d.Name == user.Username })
			if taken {
				return nil, errUserThere
			}
			return append(list, user), nil
		})
	}
	if err != nil {
		writeUsersError(w, err)
		return
	}
	noteOf(r).about(user.Username, "")
	noteOf(r).detail("rights", string(p))
	writeJSON(w, http.StatusCreated, dto.User{Username: user.Username, Rights: rightsToWire(p)})
}

// handleUpdateUser answers PUT /api/users/{name}: other rights, a new
// password, or both.
func (s *server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	body, p, ok := decodeUser(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	var changed adminauth.User
	err := s.auth.changeUser(name, "", func(u *adminauth.User) error {
		if body.Password != "" {
			next, err := adminauth.NewUser(name, body.Password)
			if err != nil {
				return err
			}
			u.PasswordHash = next.PasswordHash
		}
		if body.Rights != nil {
			u.Permission = p
		}
		changed = *u
		return nil
	})
	if err != nil {
		writeUsersError(w, err)
		return
	}
	s.checkLogins()
	noteOf(r).about(name, "")
	if body.Rights != nil {
		noteOf(r).detail("rights", string(p))
	}
	if body.Password != "" {
		noteOf(r).detail("password", "changed")
	}
	writeJSON(w, http.StatusOK, dto.User{Username: name, Rights: rightsToWire(changed.Permission)})
}

// handleDeleteUser answers DELETE /api/users/{name}.
func (s *server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	err := s.auth.changeUsers(func(list []adminauth.User) ([]adminauth.User, error) {
		rest := slices.DeleteFunc(slices.Clone(list), func(u adminauth.User) bool { return u.Username == name })
		if len(rest) == len(list) {
			return nil, errNoUser
		}
		return rest, nil
	})
	if err == nil {
		err = s.auth.sessions.RevokeUser(name)
	}
	if err != nil {
		writeUsersError(w, err)
		return
	}
	s.checkLogins()
	w.WriteHeader(http.StatusNoContent)
}

// handleChangePassword answers POST /api/me/password: people change their own
// password, so that only they know it. The login they do it with goes on.
func (s *server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	id, _ := identityOf(r)
	if id.Username == "" || id.Device != "" || !s.auth.users.Load().Has(id.Username) {
		writeUsersError(w, errNoUser)
		return
	}
	var body dto.PasswordRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	err := s.auth.changeUser(id.Username, tokenFromRequest(r), func(u *adminauth.User) error {
		if _, ok := s.auth.users.Load().Authenticate(u.Username, body.Current); !ok {
			return errOldPassword
		}
		next, err := adminauth.NewUser(u.Username, body.Password)
		if err != nil {
			return err
		}
		u.PasswordHash = next.PasswordHash
		return nil
	})
	if err != nil {
		if errors.Is(err, errOldPassword) {
			s.auth.loggedIn(r, "login", id.Username, audit.Failed, map[string]any{"error": err.Error()})
		}
		writeUsersError(w, err)
		return
	}
	s.checkLogins()
	noteOf(r).about(id.Username, "")
	w.WriteHeader(http.StatusNoContent)
}
