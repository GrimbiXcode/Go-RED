// Package bacnettest has a BACnet/IP device for tests. It runs on the server
// of github.com/otfabric/go-bacnet and is a BBMD as well, so that clients can
// find it without broadcasts.
package bacnettest

import (
	"context"
	"net/netip"
	"sync"
	"testing"

	lib "github.com/otfabric/go-bacnet"
	"github.com/otfabric/go-bacnet/bbmd"
	"github.com/otfabric/go-bacnet/bip"
	"github.com/otfabric/go-bacnet/server"
	"github.com/otfabric/go-bacnet/server/object"
)

// ID is the number of the device.
const ID = 1234

// Confirmed services, for Device.Requests.
const (
	SubscribeCOV  = 5
	ReadProperty  = 12
	ReadMultiple  = 14
	WriteProperty = 15
)

// Device is a device on 127.0.0.1. It has these objects: analog-input,1
// (21.5 °C), analog-value,1 (commandable, 20 °C), binary-output,1,
// multi-state-value,1 (3 states, commandable), characterstring-value,1 and
// integer-value,1.
type Device struct {
	Sensor   *object.Point // analog-input,1
	Setpoint *object.Point // analog-value,1
	device   *object.Device
	at       netip.AddrPort

	mu       sync.Mutex
	server   *server.Server
	silent   bool
	noMulti  bool
	requests []byte
}

// New starts a device. It stops with the test.
func New(t testing.TB) *Device {
	t.Helper()
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	d := &Device{}
	var err error
	d.device, err = object.NewDevice(object.DeviceConfig{Instance: ID, Name: "Roof unit", VendorID: 999})
	must(err)
	d.Sensor, err = object.NewAnalogInput(object.PointConfig{Instance: 1, Name: "Supply air", Description: "After the fan", Units: 62, Value: 21.5})
	must(err)
	d.Setpoint, err = object.NewAnalogValue(object.PointConfig{Instance: 1, Name: "Setpoint", Units: 62, Value: 20, Commandable: true})
	must(err)
	fan, err := object.NewBinaryOutput(object.PointConfig{Instance: 1, Name: "Fan"})
	must(err)
	mode, err := object.NewMultiStateValue(object.PointConfig{Instance: 1, Name: "Mode", NumberOfStates: 3, Commandable: true})
	must(err)
	text, err := object.NewCharacterStringValue(object.ValueConfig{Instance: 1, Name: "Text", Text: "Lüftung", Commandable: true})
	must(err)
	number, err := object.NewIntegerValue(object.ValueConfig{Instance: 1, Name: "Number", Integer: -5, Commandable: true})
	must(err)
	for _, o := range []object.Object{d.Sensor, d.Setpoint, fan, mode, text, number} {
		must(d.device.Add(o))
	}
	d.start(t, "127.0.0.1:0")
	t.Cleanup(d.stop)
	return d
}

func (d *Device) start(t testing.TB, at string) {
	t.Helper()
	udp, err := bip.ListenUDP(bip.UDPConfig{LocalAddr: at})
	if err != nil {
		t.Fatal(err)
	}
	manager, err := bbmd.New(bbmd.Config{Self: udp.Local()})
	if err != nil {
		t.Fatal(err)
	}
	s, err := server.New(d.device, server.WithTransport(&transport{Transport: udp, d: d}), server.WithBBMD(manager))
	if err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.server, d.at = s, udp.Local().Addr
	d.mu.Unlock()
}

func (d *Device) stop() {
	d.mu.Lock()
	s := d.server
	d.mu.Unlock()
	_ = s.Close()
}

// Restart makes the device forget its subscriptions.
func (d *Device) Restart(t testing.TB) {
	d.stop()
	d.start(t, d.at.String())
}

// Addr is the host:port of the device.
func (d *Device) Addr() string { return d.at.String() }

// Port is the UDP port of the device.
func (d *Device) Port() int { return int(d.at.Port()) }

// Silence makes the device ignore everything, or not any more.
func (d *Device) Silence(silent bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.silent = silent
}

// NoReadMultiple makes it a small device that reads one value at a time.
func (d *Device) NoReadMultiple() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.noMulti = true
}

// Requests returns the services of the requests since the last call.
func (d *Device) Requests() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.requests
	d.requests = nil
	return r
}

// Set sets the sensor.
func (d *Device) Set(t testing.TB, value float32) {
	if err := d.Sensor.SetPresentValue(lib.RealValue(value)); err != nil {
		t.Error(err)
	}
}

// transport sees all packets before the server does.
type transport struct {
	bip.Transport
	d *Device
}

func (t *transport) Send(ctx context.Context, p bip.OutboundPacket) error {
	if p.Broadcast {
		return nil // tests stay on this computer
	}
	return t.Transport.Send(ctx, p)
}

func (t *transport) Recv(ctx context.Context) (bip.InboundPacket, error) {
	for {
		p, err := t.Transport.Recv(ctx)
		if err != nil {
			return p, err
		}
		id, service, confirmed := confirmedRequest(p.Data)
		t.d.mu.Lock()
		silent, reject := t.d.silent, confirmed && t.d.noMulti && service == ReadMultiple
		if confirmed {
			t.d.requests = append(t.d.requests, service)
		}
		t.d.mu.Unlock()
		switch {
		case silent:
			continue
		case reject:
			_ = t.Transport.Send(ctx, bip.OutboundPacket{Data: []byte{0x81, 0x0a, 0, 9, 1, 0, 0x60, id, lib.RejectReasonUnrecognizedService}, Destination: p.ImmediatePeer})
			continue
		}
		return p, nil
	}
}

// confirmedRequest reads the service of an unsegmented confirmed request to
// the device itself.
func confirmedRequest(b []byte) (id, service byte, ok bool) {
	if len(b) < 10 || b[0] != 0x81 || b[1] != 0x0a || b[5]&0x28 != 0 || b[6]>>4 != 0 {
		return 0, 0, false
	}
	return b[8], b[9], true
}
