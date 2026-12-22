package adminauth

import (
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/GrimbiXcode/Go-RED/internal/state"
)

// Device is a paired screen, such as a tablet on the wall: it has a name and
// rights for dashboards, but no password, and stays until it is revoked.
type Device struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Permission Permission `json:"permission"`
	Created    time.Time  `json:"created"`
	// LastSeen is written at most once an hour, so a restart may lose the
	// newest one.
	LastSeen time.Time `json:"lastSeen,omitzero"`
	// TokenHash is all that is kept of the token.
	TokenHash string `json:"tokenHash"`
}

const (
	devicesSchema = 1
	// PairingTime is how long a code is good for.
	PairingTime = 10 * time.Minute

	// A client can ask for a few codes, all clients together for some more:
	// asking needs no login.
	maxPairingsPerClient = 10
	maxPairings          = 200

	seenStep  = time.Minute
	seenWrite = time.Hour

	// codeAlphabet has no characters that look alike.
	codeAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	codeLength   = 6
)

// Errors of pairing.
var (
	ErrCode     = errors.New("there is no device waiting with this code")
	ErrBusy     = errors.New("too many devices are waiting")
	ErrNoDevice = errors.New("there is no such device")
)

type pairing struct {
	secretHash, code, client string
	expires                  time.Time
	// token is set once somebody approved the device. It is kept until the
	// code expires, so an answer that got lost can be fetched again.
	token string
}

// Devices are the paired devices and those that wait for approval.
type Devices struct {
	path string
	now  func() time.Time

	mu      sync.Mutex
	list    []Device
	waiting []*pairing
	written time.Time
}

type devicesFile struct {
	SchemaVersion int      `json:"schemaVersion"`
	Devices       []Device `json:"devices"`
}

// OpenDevices loads the devices file at path (empty: keep them in memory
// only). A damaged file is set aside: the devices have to be paired again,
// but the flows run.
func OpenDevices(path string) (*Devices, error) {
	d := &Devices{path: path, now: time.Now}
	if path == "" {
		return d, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read devices: %w", err)
	}
	var f devicesFile
	err = json.Unmarshal(data, &f)
	if err == nil && f.SchemaVersion != devicesSchema {
		err = fmt.Errorf("schema version %d is not supported", f.SchemaVersion)
	}
	if err != nil {
		to := path + ".damaged"
		if err := os.Rename(path, to); err != nil {
			return nil, fmt.Errorf("set aside devices: %w", err)
		}
		slog.Error("the devices file cannot be used; every device has to be paired again", "file", to, "err", err)
		return d, nil
	}
	d.list = f.Devices
	return d, nil
}

// save writes list and then uses it; the caller holds mu.
func (d *Devices) save(list []Device) error {
	if d.path != "" {
		data, err := json.MarshalIndent(devicesFile{SchemaVersion: devicesSchema, Devices: list}, "", "  ")
		if err != nil {
			return err
		}
		if err := state.WriteFileAtomic(d.path, data, 0o600); err != nil {
			return fmt.Errorf("save devices: %w", err)
		}
	}
	d.list, d.written = list, d.now()
	return nil
}

func randomToken(size int) string {
	raw := make([]byte, size)
	_, _ = rand.Read(raw) // never fails (crypto/rand)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func randomCode() string {
	raw := make([]byte, codeLength)
	_, _ = rand.Read(raw)
	for i := range raw {
		raw[i] = codeAlphabet[int(raw[i])%len(codeAlphabet)]
	}
	return string(raw)
}

// NormalizeCode undoes how people write a code.
func NormalizeCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToUpper(code))
}

// expire forgets old codes; the caller holds mu.
func (d *Devices) expire() {
	now := d.now()
	d.waiting = slices.DeleteFunc(d.waiting, func(p *pairing) bool { return !now.Before(p.expires) })
}

// Begin starts to pair a device. The device shows code, which somebody with
// the right to do so approves, and asks with secret whether that happened.
func (d *Devices) Begin(client string) (code, secret string, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.expire()
	mine := 0
	for _, p := range d.waiting {
		if p.client == client {
			mine++
		}
	}
	if mine >= maxPairingsPerClient || len(d.waiting) >= maxPairings {
		return "", "", ErrBusy
	}
	for code == "" || slices.ContainsFunc(d.waiting, func(p *pairing) bool { return p.code == code }) {
		code = randomCode()
	}
	secret = randomToken(32)
	d.waiting = append(d.waiting, &pairing{secretHash: hashToken(secret), code: code, client: client, expires: d.now().Add(PairingTime)})
	return code, secret, nil
}

// Collect returns the token of an approved device, empty while it waits.
func (d *Devices) Collect(secret string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.expire()
	hash := hashToken(secret)
	for _, p := range d.waiting {
		if p.secretHash == hash {
			return p.token, nil
		}
	}
	return "", ErrCode
}

// Approve pairs the device that shows code.
func (d *Devices) Approve(code, name string, p Permission) (Device, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.expire()
	code = NormalizeCode(code)
	i := slices.IndexFunc(d.waiting, func(p *pairing) bool { return p.code == code && p.token == "" })
	if i < 0 {
		return Device{}, ErrCode
	}
	token := randomToken(32)
	device := Device{ID: strings.ToLower(randomCode() + randomCode()), Name: name, Permission: p, Created: d.now().UTC(), TokenHash: hashToken(token)}
	if err := d.save(append(slices.Clone(d.list), device)); err != nil {
		return Device{}, err
	}
	d.waiting[i].token = token
	return device, nil
}

// List returns the devices by name.
func (d *Devices) List() []Device {
	d.mu.Lock()
	defer d.mu.Unlock()
	list := slices.Clone(d.list)
	slices.SortFunc(list, func(a, b Device) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	return list
}

// Update changes name and rights of a device.
func (d *Devices) Update(id, name string, p Permission) (Device, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	list := slices.Clone(d.list)
	i := slices.IndexFunc(list, func(x Device) bool { return x.ID == id })
	if i < 0 {
		return Device{}, ErrNoDevice
	}
	list[i].Name, list[i].Permission = name, p
	return list[i], d.save(list)
}

// Revoke ends the access of a device.
func (d *Devices) Revoke(id string) error {
	return d.remove(func(x Device) bool { return x.ID == id })
}

// RevokeToken ends the access of the device with this token.
func (d *Devices) RevokeToken(token string) error {
	hash := hashToken(token)
	return d.remove(func(x Device) bool { return x.TokenHash == hash })
}

func (d *Devices) remove(match func(Device) bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	kept := slices.DeleteFunc(slices.Clone(d.list), match)
	if len(kept) == len(d.list) {
		return ErrNoDevice
	}
	return d.save(kept)
}

// ForgetDashboard takes the rights for a dashboard from every device, so a
// later one with the same ID does not inherit them.
func (d *Devices) ForgetDashboard(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	list, changed := slices.Clone(d.list), false
	for i := range list {
		rights := list[i].Permission.Dashboards()
		if _, ok := rights[id]; ok {
			delete(rights, id)
			list[i].Permission, changed = ForDashboards(rights), true
		}
	}
	if !changed {
		return nil
	}
	return d.save(list)
}

// Lookup returns the device of a token and notes that it was there.
func (d *Devices) Lookup(token string) (Device, bool) {
	hash := hashToken(token)
	d.mu.Lock()
	defer d.mu.Unlock()
	i := slices.IndexFunc(d.list, func(x Device) bool { return x.TokenHash == hash })
	if i < 0 {
		return Device{}, false
	}
	now := d.now().UTC()
	if now.Sub(d.list[i].LastSeen) >= seenStep {
		d.list[i].LastSeen = now
		if now.Sub(d.written) >= seenWrite {
			if err := d.save(d.list); err != nil {
				slog.Warn("devices could not be written", "err", err)
			}
		}
	}
	return d.list[i], true
}
