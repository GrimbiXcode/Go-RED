package adminauth

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/GrimbiXcode/Go-RED/internal/state"
)

const (
	storedSchema = 1
	// MinPasswordLength is what a password set through Go-RED needs; there
	// is no second factor.
	MinPasswordLength = 12
	maxPasswordBytes  = 72 // bcrypt ignores the rest
	maxUsernameLength = 64
)

// Errors of NewUser.
var (
	ErrUsername = fmt.Errorf("the user name needs 1 to %d printable characters", maxUsernameLength)
	ErrPassword = fmt.Errorf("the password needs at least %d characters and at most %d bytes", MinPasswordLength, maxPasswordBytes)
)

type storedUser struct {
	Username   string     `json:"username"`
	Password   string     `json:"password"`
	Permission Permission `json:"permission"`
}

type storedUsers struct {
	SchemaVersion int          `json:"schemaVersion"`
	Users         []storedUser `json:"users"`
}

// NewUser checks a name and a password somebody typed and returns the user
// with full permission.
func NewUser(username, password string) (User, error) {
	username = strings.TrimSpace(username)
	if n := utf8.RuneCountInString(username); n == 0 || n > maxUsernameLength || !utf8.ValidString(username) ||
		strings.ContainsFunc(username, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return User{}, ErrUsername
	}
	if utf8.RuneCountInString(password) < MinPasswordLength || len(password) > maxPasswordBytes {
		return User{}, ErrPassword
	}
	hash, err := HashPassword(password)
	if err != nil {
		return User{}, err
	}
	return User{Username: username, PasswordHash: hash, Permission: PermissionAll}, nil
}

// LoadUsers reads the users that were created through Go-RED instead of
// the config file. A missing file means none (nil); one that cannot be used
// is an error, because a server without users is open.
func LoadUsers(path string) ([]User, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read users: %w", err)
	}
	var stored storedUsers
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("users file %s: %w", path, err)
	}
	if stored.SchemaVersion != storedSchema || len(stored.Users) == 0 {
		return nil, fmt.Errorf("users file %s: no users in a format this version knows", path)
	}
	users := make([]User, 0, len(stored.Users))
	for _, u := range stored.Users {
		p, err := ParsePermission(string(u.Permission))
		if err != nil {
			return nil, fmt.Errorf("users file %s: user %q: %w", path, u.Username, err)
		}
		users = append(users, User{Username: u.Username, PasswordHash: u.Password, Permission: p})
	}
	return users, nil
}

// SaveUsers writes the users file, readable by the server's user only.
func SaveUsers(path string, users []User) error {
	stored := storedUsers{SchemaVersion: storedSchema}
	for _, u := range users {
		stored.Users = append(stored.Users, storedUser{Username: u.Username, Password: u.PasswordHash, Permission: u.Permission})
	}
	data, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return err
	}
	return state.WriteFileAtomic(path, data, 0o600)
}
