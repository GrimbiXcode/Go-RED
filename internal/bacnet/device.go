package bacnet

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	lib "github.com/otfabric/go-bacnet"
	"github.com/otfabric/go-bacnet/bip"
	"github.com/otfabric/go-bacnet/client"
	"github.com/otfabric/go-bacnet/service"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
)

// Tag is a named value of a device.
type Tag struct {
	Name     string
	Object   lib.ObjectIdentifier
	Property lib.PropertyReference
	Unit     string
}

// Write is a value for a tag. A nil value takes back what was written with
// the same priority.
type Write struct {
	Tag
	Value any
}

// Place says where a device is.
type Place struct {
	ByID    bool
	ID      uint32 // the number of the device
	Address string // host:port of the device or of the router to it
	Network uint16 // behind the router, 0 for none
	MAC     string // there
}

// Check checks a place.
func (p Place) Check() error {
	switch {
	case p.ByID && p.ID >= lib.WildcardInstance:
		return fmt.Errorf("the numbers of devices go from 0 to %d", lib.WildcardInstance-1)
	case !p.ByID && p.Network == math.MaxUint16:
		return errors.New("the numbers of networks go from 1 to 65534")
	case !p.ByID && p.Network > 0:
		_, err := parseMAC(p.MAC)
		return err
	}
	return nil
}

// Device is a device a Client talks to, with one request at a time: many
// devices are small, or share a slow line with others.
type Device struct {
	client *Client
	place  Place
	turn   chan struct{}

	mu     sync.Mutex
	target *client.Target
	single bool // it reads one value at a time only
	kinds  map[string]lib.ValueKind
}

// Device returns the device at a place.
func (c *Client) Device(p Place) *Device {
	return &Device{client: c, place: p, turn: make(chan struct{}, 1), kinds: map[string]lib.ValueKind{}}
}

// begin waits for its turn and finds the device. Call end.
func (d *Device) begin(ctx context.Context) (open *client.Client, to client.Target, end func(*error), err error) {
	select {
	case d.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, to, nil, ctx.Err()
	}
	end = func(err *error) {
		// It may have got another address.
		if errors.Is(*err, ErrNoAnswer) {
			d.forget()
		}
		<-d.turn
	}
	if open, to, err = d.find(ctx); err != nil {
		<-d.turn
		return nil, to, nil, err
	}
	return open, to, end, nil
}

// forget has the address looked up again for the next request.
func (d *Device) forget() {
	d.mu.Lock()
	d.target = nil
	d.mu.Unlock()
}

func (d *Device) find(ctx context.Context) (*client.Client, client.Target, error) {
	open, err := d.client.get(ctx)
	if err != nil {
		return nil, client.Target{}, err
	}
	d.mu.Lock()
	known := d.target
	d.mu.Unlock()
	if known != nil {
		return open, *known, nil
	}
	var to client.Target
	if d.place.ByID {
		to, err = d.client.locate(ctx, open, d.place.ID)
	} else {
		to, err = d.client.at(ctx, d.place)
	}
	if err != nil {
		return nil, to, err
	}
	d.mu.Lock()
	d.target = &to
	d.mu.Unlock()
	return open, to, nil
}

func (c *Client) at(ctx context.Context, p Place) (to client.Target, err error) {
	at, err := c.guard.Resolve(ctx, p.Address)
	if err != nil {
		return to, err
	}
	c.mu.Lock()
	c.resolved[at] = true
	c.mu.Unlock()
	to.Endpoint = bip.NewEndpoint(at)
	if p.Network > 0 {
		mac, err := parseMAC(p.MAC)
		if err != nil {
			return to, err
		}
		to.Address = lib.RemoteStation(p.Network, mac)
	}
	return to, nil
}

// locate asks where the device with this number is.
func (c *Client) locate(ctx context.Context, open *client.Client, id uint32) (to client.Target, err error) {
	if err := c.registered(ctx, open); err != nil {
		return to, err
	}
	look := time.NewTicker(10 * time.Millisecond)
	defer look.Stop()
	for range c.settings.Retries + 1 {
		since := time.Now()
		err := open.SendWhoIs(ctx, bip.NewEndpoint(c.settings.broadcast()), true, client.DiscoveryOptions{LowLimit: &id, HighLimit: &id})
		if err != nil {
			return to, plain(err)
		}
		for time.Since(since) < c.settings.Timeout {
			select {
			case <-ctx.Done():
				return to, ctx.Err()
			case <-look.C:
			}
			for _, seen := range open.Devices() {
				if seen.Instance == id && !seen.LastSeen.Before(since) {
					return seen.Target(), nil
				}
			}
		}
	}
	return to, fmt.Errorf("%w: nobody answers to the number %d", ErrNotFound, id)
}

// Read reads tags and returns their values by name.
func (d *Device) Read(ctx context.Context, tags []Tag) (_ map[string]any, err error) {
	open, to, end, err := d.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer end(&err)
	raw, err := d.read(ctx, open, to, tags)
	if err != nil {
		return nil, err
	}
	values := make(map[string]any, len(tags))
	for i, t := range tags {
		if values[t.Name], err = decode(t.Object.Type, t.Property.Identifier, raw[i]); err != nil {
			return nil, fmt.Errorf("reading %s: %w", t.Name, err)
		}
	}
	return values, nil
}

func (d *Device) read(ctx context.Context, open *client.Client, to client.Target, tags []Tag) ([]lib.ApplicationValue, error) {
	results, err := d.many(ctx, open, to, tags)
	if err != nil {
		return nil, err
	}
	values := make([]lib.ApplicationValue, len(tags))
	for i, r := range results {
		if r.Err != nil {
			return nil, fmt.Errorf("reading %s: %w", tags[i].Name, plain(r.Err))
		}
		values[i] = r.Value
	}
	return values, nil
}

// many reads tags with as few requests as the device allows. What the device
// refuses is in the results.
func (d *Device) many(ctx context.Context, open *client.Client, to client.Target, tags []Tag) ([]service.PropertyResult, error) {
	results := make([]service.PropertyResult, len(tags))
	d.mu.Lock()
	single := d.single || len(tags) == 1
	d.mu.Unlock()
	if !single {
		specs := make([]service.ReadAccessSpecification, len(tags))
		for i, t := range tags {
			specs[i] = service.ReadAccessSpecification{Object: t.Object, Properties: []lib.PropertyReference{t.Property}}
		}
		answers, err := open.ReadPropertyMultipleBatched(ctx, to, specs, client.RPMBatchOptions{MaxBatches: 64 + 2*len(tags)})
		complete := err == nil && len(answers) == len(tags)
		for i := 0; complete && i < len(answers); i++ {
			if complete = len(answers[i].Properties) == 1; complete {
				results[i] = answers[i].Properties[0]
			}
		}
		if complete {
			return results, nil
		}
		if err != nil && !refused(err) {
			return nil, plain(err)
		}
		var reject *lib.RejectError
		if errors.As(err, &reject) && reject.Reason == lib.RejectReasonUnrecognizedService {
			d.mu.Lock()
			d.single = true
			d.mu.Unlock()
		}
	}
	for i, t := range tags {
		value, err := open.ReadProperty(ctx, to, t.Object, t.Property)
		if err != nil && !refused(err) {
			return nil, plain(err)
		}
		results[i] = service.PropertyResult{Property: t.Property, Value: value, Err: err}
	}
	return results, nil
}

// Write writes values one after the other. It asks for the types first and
// checks all values before the first one is written. Nothing is repeated.
func (d *Device) Write(ctx context.Context, writes []Write, priority uint8) (err error) {
	open, to, end, err := d.begin(ctx)
	if err != nil {
		return err
	}
	defer end(&err)
	if err := d.learn(ctx, open, to, writes); err != nil {
		return err
	}
	values := make([]lib.ApplicationValue, len(writes))
	for i, w := range writes {
		if w.Value == nil {
			values[i] = lib.NullValue()
			continue
		}
		if values[i], err = encode(d.kind(w.Tag), isSwitch(w.Object.Type, w.Property.Identifier), w.Value); err != nil {
			return fmt.Errorf("%s: %w", w.Name, err)
		}
	}
	for i, w := range writes {
		err := open.WriteProperty(ctx, to, w.Object, w.Property, values[i], &priority)
		if err == nil {
			continue
		}
		d.mu.Lock()
		delete(d.kinds, w.key()) // the device may have a new program
		d.mu.Unlock()
		var unknown *lib.OutcomeUnknownError
		if errors.As(err, &unknown) {
			cause := plain(unknown.Cause)
			if ctx.Err() != nil {
				cause = ctx.Err()
			}
			err = fmt.Errorf("%w; the device may have carried out the write", cause)
		} else {
			err = plain(err)
		}
		if i > 0 {
			err = fmt.Errorf("%w (%d of %d values are written)", err, i, len(writes))
		}
		return fmt.Errorf("writing %s: %w", w.Name, err)
	}
	return nil
}

func (t Tag) key() string {
	index := int64(-1)
	if t.Property.ArrayIndex != nil {
		index = int64(*t.Property.ArrayIndex)
	}
	return fmt.Sprint(t.Object.Type, " ", t.Object.Instance, " ", uint32(t.Property.Identifier), " ", index)
}

func (d *Device) kind(t Tag) lib.ValueKind {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.kinds[t.key()]
}

// learn asks the device for the types of what is written, once.
func (d *Device) learn(ctx context.Context, open *client.Client, to client.Target, writes []Write) error {
	var tags []Tag
	for _, w := range writes {
		if w.Value != nil && d.kind(w.Tag) == lib.ValueNull {
			tags = append(tags, w.Tag)
		}
	}
	if len(tags) == 0 {
		return nil
	}
	values, err := d.read(ctx, open, to, tags)
	if err != nil {
		return fmt.Errorf("the type of the value: %w", err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, t := range tags {
		d.kinds[t.key()] = values[i].Kind
	}
	return nil
}

// encode makes a value of the type the device has.
func encode(kind lib.ValueKind, onOff bool, v any) (lib.ApplicationValue, error) {
	var none lib.ApplicationValue
	switch kind {
	case lib.ValueBoolean:
		b, ok := base.ToBool(v)
		if !ok {
			return none, fmt.Errorf("%v is not true or false", v)
		}
		return lib.BoolValue(b), nil
	case lib.ValueCharacterString:
		s, ok := v.(string)
		if !ok {
			return none, errors.New("a text is required")
		}
		return lib.ApplicationValue{Kind: kind, Character: lib.CharacterString{Encoding: lib.CharacterEncodingUTF8, Value: strings.ToValidUTF8(s, "\uFFFD")}}, nil
	case lib.ValueOctetString:
		b, ok := v.([]byte)
		if !ok {
			return none, errors.New("a buffer is required")
		}
		return lib.ApplicationValue{Kind: kind, OctetString: b}, nil
	case lib.ValueUnsigned, lib.ValueSigned, lib.ValueReal, lib.ValueDouble, lib.ValueEnumerated:
	default:
		return none, errors.New("values of this type cannot be written")
	}
	if onOff && kind == lib.ValueEnumerated {
		b, ok := base.ToBool(v)
		if !ok {
			return none, fmt.Errorf("%v is not true or false", v)
		}
		out := lib.ApplicationValue{Kind: kind}
		if b {
			out.Enumerated = 1
		}
		return out, nil
	}
	if b, ok := v.(bool); ok {
		return none, fmt.Errorf("%v is not a number", b)
	}
	f, ok := base.ParseFloat(v)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
		return none, fmt.Errorf("%v is not a number", v)
	}
	switch kind {
	case lib.ValueReal:
		if math.Abs(f) > math.MaxFloat32 {
			return none, fmt.Errorf("%v is out of range", v)
		}
		return lib.RealValue(float32(f)), nil
	case lib.ValueDouble:
		return lib.DoubleValue(f), nil
	}
	low, high := 0.0, float64(math.MaxUint32)
	if kind == lib.ValueSigned {
		low, high = math.MinInt32, math.MaxInt32
	}
	switch {
	case f != math.Trunc(f):
		return none, fmt.Errorf("%v is not a whole number", v)
	case f < low || f > high:
		return none, fmt.Errorf("%v is out of range", v)
	case kind == lib.ValueSigned:
		return lib.SignedValue(int64(f)), nil
	case kind == lib.ValueUnsigned:
		return lib.UnsignedValue(uint64(f)), nil
	}
	return lib.ApplicationValue{Kind: kind, Enumerated: uint32(f)}, nil
}

// refused reports whether the device answered with a no.
func refused(err error) bool {
	var response *lib.ErrorResponse
	var reject *lib.RejectError
	var abort *lib.AbortError
	return errors.As(err, &response) || errors.As(err, &reject) || errors.As(err, &abort)
}

// Refusal is a no of the device.
type Refusal struct{ reason string }

func (r Refusal) Error() string { return r.reason }

// plain puts the errors of the library into words.
func plain(err error) error {
	var response *lib.ErrorResponse
	var reject *lib.RejectError
	var abort *lib.AbortError
	switch {
	case errors.As(err, &response):
		switch response.Code {
		case lib.ErrorCodeUnknownObject:
			return Refusal{"the device has no such object"}
		case lib.ErrorCodeUnknownProperty:
			return Refusal{"the object has no such property"}
		case lib.ErrorCodeWriteAccessDenied:
			return Refusal{"the device does not let this be written (write-access-denied)"}
		}
		return Refusal{fmt.Sprintf("the device refused it: %s", lib.ErrorCodeName(response.Code))}
	case errors.As(err, &reject):
		return Refusal{fmt.Sprintf("the device refused it: %s", lib.RejectReasonName(reject.Reason))}
	case errors.As(err, &abort):
		return Refusal{fmt.Sprintf("the device broke off: %s", lib.AbortReasonName(abort.Reason))}
	case errors.Is(err, lib.ErrTimeout):
		return ErrNoAnswer
	case errors.Is(err, lib.ErrClosed):
		return net.ErrClosed
	}
	return err
}

// Object is an object of a device.
type Object struct {
	Object      string // as ParseObject reads it
	Name        string
	Description string
	Unit        string
	Value       any
}

// maxObjects is how many objects Objects lists.
const maxObjects = 20000

// Objects lists what the device has.
func (d *Device) Objects(ctx context.Context) (_ []Object, err error) {
	open, to, end, err := d.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer end(&err)
	id := lib.AnyDevice()
	if d.place.ByID {
		id.Instance = d.place.ID
	}
	ids, err := open.ReadObjectList(ctx, to, id, maxObjects)
	if err != nil {
		return nil, fmt.Errorf("reading the list of objects: %w", plain(err))
	}
	properties := []lib.PropertyIdentifier{lib.PropertyObjectName, lib.PropertyDescription, lib.PropertyUnits, lib.PropertyPresentValue}
	var tags []Tag
	for _, id := range ids {
		for _, p := range properties {
			tags = append(tags, Tag{Object: id, Property: lib.PropertyReference{Identifier: p}})
		}
	}
	results, err := d.many(ctx, open, to, tags)
	if err != nil {
		return nil, err
	}
	objects := make([]Object, len(ids))
	for i, id := range ids {
		o := Object{Object: ObjectText(id)}
		text := func(r service.PropertyResult) string {
			s, _ := r.Value.Character.Text()
			return s
		}
		r := results[i*len(properties):]
		o.Name, o.Description = text(r[0]), text(r[1])
		if r[2].Err == nil && r[2].Value.Kind == lib.ValueEnumerated {
			o.Unit = units[r[2].Value.Enumerated]
		}
		if r[3].Err == nil {
			o.Value, _ = decode(id.Type, lib.PropertyPresentValue, r[3].Value)
		}
		objects[i] = o
	}
	return objects, nil
}

// Name reads the name of the device itself.
func (d *Device) Name(ctx context.Context) (string, error) {
	values, err := d.Read(ctx, []Tag{{Name: "name", Object: lib.ObjectIdentifier{Type: lib.ObjectTypeDevice, Instance: d.place.ID}, Property: lib.PropertyReference{Identifier: lib.PropertyObjectName}}})
	name, _ := values["name"].(string)
	return name, err
}

// Place is where the device was found.
func (f Found) Place() Place {
	at, _ := netip.ParseAddrPort(f.Address)
	return Place{ID: f.ID, Address: at.String(), Network: f.Network, MAC: f.MAC}
}
