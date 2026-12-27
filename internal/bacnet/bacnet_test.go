package bacnet_test

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/GrimbiXcode/Go-RED/internal/bacnet"
	"github.com/GrimbiXcode/Go-RED/internal/bacnet/bacnettest"
)

var everywhere = bacnet.Guard{
	Check: func(string) error { return nil },
	Resolve: func(_ context.Context, address string) (netip.AddrPort, error) {
		return netip.ParseAddrPort(strings.Replace(address, "localhost", "127.0.0.1", 1))
	},
}

func newClient(t *testing.T, guard bacnet.Guard, change ...func(*bacnet.Settings)) *bacnet.Client {
	s := bacnet.Settings{Timeout: 100 * time.Millisecond, Retries: 1}
	for _, f := range change {
		f(&s)
	}
	c := bacnet.NewClient(s, guard)
	t.Cleanup(c.Close)
	return c
}

func direct(t *testing.T) (*bacnettest.Device, *bacnet.Device) {
	d := bacnettest.New(t)
	return d, newClient(t, everywhere).Device(bacnet.Place{Address: d.Addr()})
}

func tag(t testing.TB, object string, property ...string) bacnet.Tag {
	o, err := bacnet.ParseObject(object)
	require.NoError(t, err)
	p, err := bacnet.ParseProperty(strings.Join(append(property, "present-value")[:1], ""))
	require.NoError(t, err)
	return bacnet.Tag{Name: strings.TrimSpace(object + " " + strings.Join(property, "")), Object: o, Property: p}
}

var all = []string{"AI 1", "AV 1", "BO 1", "MV 1", "CSV 1", "IV 1"}

func TestReadAndWrite(t *testing.T) {
	for _, small := range []bool{false, true} {
		device, d := direct(t)
		if small {
			device.NoReadMultiple()
		}
		tags := []bacnet.Tag{tag(t, "AI 1", "object-name"), tag(t, "AI 1", "status-flags"), tag(t, "AV 1", "priority-array"), tag(t, "AV 1", "priority-array[8]"), tag(t, "device 1234", "object-list[1]"), tag(t, "AI 1", "out-of-service")}
		for _, o := range all {
			tags = append(tags, tag(t, o))
		}
		values, err := d.Read(t.Context(), tags)
		require.NoError(t, err)
		empty := make([]any, 16)
		assert.Equal(t, map[string]any{
			"AI 1 object-name": "Supply air", "AI 1 status-flags": map[string]any{"inAlarm": false, "fault": false, "overridden": false, "outOfService": false},
			"AV 1 priority-array": empty, "AV 1 priority-array[8]": nil, "device 1234 object-list[1]": "device,1234", "AI 1 out-of-service": false,
			"AI 1": 21.5, "AV 1": 20.0, "BO 1": false, "MV 1": 1.0, "CSV 1": "Lüftung", "IV 1": -5.0,
		}, values)
		assert.Len(t, device.Requests(), map[bool]int{false: 1, true: 1 + len(tags)}[small])

		writes := []bacnet.Write{{Tag: tag(t, "AV 1"), Value: 23.1}, {Tag: tag(t, "BO 1"), Value: true}, {Tag: tag(t, "MV 1"), Value: 3.0}, {Tag: tag(t, "CSV 1"), Value: "aus"}, {Tag: tag(t, "IV 1"), Value: "-7"}}
		require.NoError(t, d.Write(t.Context(), writes, 8))
		values, err = d.Read(t.Context(), append(tags[2:3], tags[7:]...))
		require.NoError(t, err)
		empty[7] = 23.1
		assert.Equal(t, map[string]any{"AV 1 priority-array": empty, "AV 1": 23.1, "BO 1": true, "MV 1": 3.0, "CSV 1": "aus", "IV 1": -7.0}, values)

		// What is written with another priority stays, null takes it back.
		device.Requests()
		require.NoError(t, d.Write(t.Context(), []bacnet.Write{{Tag: tag(t, "AV 1"), Value: 5.0}}, 16))
		assert.Equal(t, []byte{bacnettest.WriteProperty}, device.Requests(), "the type is known")
		values, _ = d.Read(t.Context(), []bacnet.Tag{tag(t, "AV 1")})
		assert.Equal(t, 23.1, values["AV 1"])
		require.NoError(t, d.Write(t.Context(), []bacnet.Write{{Tag: tag(t, "AV 1")}}, 8))
		values, _ = d.Read(t.Context(), []bacnet.Tag{tag(t, "AV 1")})
		assert.Equal(t, 5.0, values["AV 1"])
	}
}

func TestNothingIsWrittenIfOneValueIsWrong(t *testing.T) {
	device, d := direct(t)
	good := bacnet.Write{Tag: tag(t, "AV 1"), Value: 5.0}
	for name, w := range map[string]bacnet.Write{
		"text": {Tag: tag(t, "AV 1"), Value: "warm"}, "range": {Tag: tag(t, "AV 1"), Value: 1e39}, "bool": {Tag: tag(t, "AV 1"), Value: true}, "switch": {Tag: tag(t, "BO 1"), Value: 2.0},
		"half": {Tag: tag(t, "MV 1"), Value: 1.5}, "negative": {Tag: tag(t, "MV 1"), Value: -1.0}, "number as text": {Tag: tag(t, "CSV 1"), Value: 5.0},
		"no such object": {Tag: tag(t, "AV 9"), Value: 1.0}, "list": {Tag: tag(t, "AV 1", "priority-array"), Value: 1.0},
	} {
		device.Requests()
		assert.Error(t, d.Write(t.Context(), []bacnet.Write{good, w}, 8), name)
		assert.NotContains(t, device.Requests(), byte(bacnettest.WriteProperty), name)
	}
	err := d.Write(t.Context(), []bacnet.Write{good, {Tag: tag(t, "AI 1"), Value: 1.0}}, 8)
	assert.ErrorContains(t, err, "writing AI 1: the device does not let this be written")
	assert.ErrorContains(t, err, "1 of 2 values are written")
	err = d.Write(t.Context(), []bacnet.Write{{Tag: tag(t, "MV 1"), Value: 9.0}}, 8)
	assert.ErrorContains(t, err, "value-out-of-range")
}

func TestRefusedReads(t *testing.T) {
	_, d := direct(t)
	for want, tg := range map[string]bacnet.Tag{"reading AI 9: the device has no such object": tag(t, "AI 9"), "the object has no such property": tag(t, "AI 1", "priority-array")} {
		for _, tags := range [][]bacnet.Tag{{tg}, {tag(t, "AI 1"), tg}} {
			values, err := d.Read(t.Context(), tags)
			assert.ErrorContains(t, err, want)
			assert.ErrorAs(t, err, &bacnet.Refusal{})
			assert.Nil(t, values)
		}
	}
}

func TestNoAnswer(t *testing.T) {
	device, d := direct(t)
	device.Silence(true)
	_, err := d.Read(t.Context(), []bacnet.Tag{tag(t, "AI 1")})
	assert.ErrorIs(t, err, bacnet.ErrNoAnswer)
	assert.Len(t, device.Requests(), 2, "a read is repeated")
	device.Silence(false)
	_, err = d.Read(t.Context(), []bacnet.Tag{tag(t, "AI 1")})
	require.NoError(t, err)

	write := []bacnet.Write{{Tag: tag(t, "AV 1"), Value: 5.0}}
	require.NoError(t, d.Write(t.Context(), write, 8))
	device.Silence(true)
	device.Requests()
	err = d.Write(t.Context(), write, 8)
	assert.ErrorIs(t, err, bacnet.ErrNoAnswer)
	assert.ErrorContains(t, err, "may have carried out the write")
	assert.Len(t, device.Requests(), 1, "a write is not repeated")

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = d.Read(ctx, []bacnet.Tag{tag(t, "AI 1")})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 90*time.Millisecond)
}

func TestFindingDevices(t *testing.T) {
	device := bacnettest.New(t)
	c := newClient(t, everywhere, func(s *bacnet.Settings) { s.BBMD, s.Timeout = device.Addr(), 300*time.Millisecond })
	found, err := c.Discover(t.Context(), 0, 4194303, 100*time.Millisecond)
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, bacnet.Found{ID: bacnettest.ID, Address: device.Addr(), Vendor: 999, MaxAPDU: 1476}, found[0])
	name, err := c.Device(found[0].Place()).Name(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "Roof unit", name)
	found, err = c.Discover(t.Context(), 1, 1000, 50*time.Millisecond)
	require.NoError(t, err)
	assert.Empty(t, found)

	d := c.Device(bacnet.Place{ByID: true, ID: bacnettest.ID})
	values, err := d.Read(t.Context(), []bacnet.Tag{tag(t, "AI 1")})
	require.NoError(t, err)
	assert.Equal(t, 21.5, values["AI 1"])
	_, err = c.Device(bacnet.Place{ByID: true, ID: 7}).Read(t.Context(), []bacnet.Tag{tag(t, "AI 1")})
	assert.ErrorIs(t, err, bacnet.ErrNotFound)

	objects, err := d.Objects(t.Context())
	require.NoError(t, err)
	require.Len(t, objects, 7)
	assert.Contains(t, objects, bacnet.Object{Object: "analog-input,1", Name: "Supply air", Description: "After the fan", Unit: "°C", Value: 21.5})
	assert.Contains(t, objects, bacnet.Object{Object: "binary-output,1", Name: "Fan", Value: false})
}

func TestGuard(t *testing.T) {
	device := bacnettest.New(t)
	no := errors.New("not released")
	guard := bacnet.Guard{Check: func(string) error { return no }, Resolve: func(context.Context, string) (netip.AddrPort, error) { return netip.AddrPort{}, no }}
	c := newClient(t, guard)
	_, err := c.Device(bacnet.Place{Address: device.Addr()}).Read(t.Context(), []bacnet.Tag{tag(t, "AI 1")})
	assert.ErrorIs(t, err, no)
	_, err = c.Discover(t.Context(), 0, 4194303, time.Millisecond)
	assert.ErrorIs(t, err, no)
	assert.ErrorContains(t, err, "255.255.255.255:47808")
	_, err = c.Device(bacnet.Place{ByID: true, ID: 7}).Read(t.Context(), []bacnet.Tag{tag(t, "AI 1")})
	assert.ErrorIs(t, err, no)

	// A name is enough, if the server releases it.
	guard.Resolve = everywhere.Resolve
	_, err = newClient(t, guard).Device(bacnet.Place{Address: strings.Replace(device.Addr(), "127.0.0.1", "localhost", 1)}).Read(t.Context(), []bacnet.Tag{tag(t, "AI 1")})
	assert.NoError(t, err)
	assert.Len(t, device.Requests(), 1)
}

type changes struct {
	sync.Mutex
	changes []bacnet.Change
	states  []error
}

func (c *changes) change(x bacnet.Change) {
	c.Lock()
	defer c.Unlock()
	c.changes = append(c.changes, x)
}
func (c *changes) state(err error) { c.Lock(); defer c.Unlock(); c.states = append(c.states, err) }
func (c *changes) last() (n int, value any, failed error) {
	c.Lock()
	defer c.Unlock()
	if n = len(c.changes); n > 0 {
		value = c.changes[n-1].Value
	}
	if len(c.states) > 0 {
		failed = c.states[len(c.states)-1]
	}
	return
}

func (c *changes) failures() (failures []error) {
	c.Lock()
	defer c.Unlock()
	for _, err := range c.states {
		if err != nil {
			failures = append(failures, err)
		}
	}
	return
}

func TestSubscribe(t *testing.T) {
	for _, confirmed := range []bool{true, false} {
		device, d := direct(t)
		ctx, cancel := context.WithCancel(t.Context())
		got, done := &changes{}, make(chan struct{})
		go func() {
			defer close(done)
			d.Subscribe(ctx, tag(t, "AI 1"), bacnet.Subscription{Lifetime: 2 * time.Second, Confirmed: confirmed, Retry: 20 * time.Millisecond}, got.change, got.state)
		}()
		is := func(want any) func() bool { return func() bool { _, v, _ := got.last(); return v == want } }
		require.Eventually(t, is(21.5), 2*time.Second, time.Millisecond, "the value at the start")
		device.Set(t, 22)
		require.Eventually(t, is(22.0), 2*time.Second, time.Millisecond)
		assert.Equal(t, map[string]any{"inAlarm": false, "fault": false, "overridden": false, "outOfService": false}, got.changes[0].Flags)

		device.Restart(t) // it forgets who has subscribed
		device.Set(t, 23)
		require.Eventually(t, is(23.0), 3*time.Second, 5*time.Millisecond, "renewing brings the value")

		device.Silence(true)
		require.Eventually(t, func() bool { _, _, err := got.last(); return errors.Is(err, bacnet.ErrNoAnswer) }, 3*time.Second, 5*time.Millisecond)
		for _, err := range got.failures() {
			assert.ErrorIs(t, err, bacnet.ErrNoAnswer, "also when a renewal gets no answer")
		}
		device.Silence(false)
		device.Set(t, 24)
		require.Eventually(t, is(24.0), 2*time.Second, 5*time.Millisecond)
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("it does not end")
		}
	}
}

// A device that is off must not hold up a flow that stops.
func TestSubscribeEndsWithoutTheDevice(t *testing.T) {
	device := bacnettest.New(t)
	d := newClient(t, everywhere, func(s *bacnet.Settings) { s.Timeout = 10 * time.Second }).Device(bacnet.Place{Address: device.Addr()})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	got, done := &changes{}, make(chan struct{})
	go func() {
		defer close(done)
		d.Subscribe(ctx, tag(t, "AI 1"), bacnet.Subscription{Lifetime: time.Minute, Retry: time.Second}, got.change, got.state)
	}()
	require.Eventually(t, func() bool { n, _, _ := got.last(); return n > 0 }, 2*time.Second, time.Millisecond)
	device.Silence(true)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("it does not end")
	}
}

func TestSubscribeToWhatIsNotThere(t *testing.T) {
	_, d := direct(t)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
	defer cancel()
	got := &changes{}
	d.Subscribe(ctx, tag(t, "AI 9"), bacnet.Subscription{Lifetime: time.Minute, Retry: 20 * time.Millisecond}, got.change, got.state)
	_, _, err := got.last()
	assert.ErrorContains(t, err, "AI 9: the device has no such object")
}

func TestClosedAndPortInUse(t *testing.T) {
	device := bacnettest.New(t)
	c := newClient(t, everywhere)
	c.Close()
	_, err := c.Device(bacnet.Place{Address: device.Addr()}).Read(t.Context(), []bacnet.Tag{tag(t, "AI 1")})
	assert.Error(t, err)
	_, err = newClient(t, everywhere, func(s *bacnet.Settings) { s.Port = device.Port() }).Discover(t.Context(), 0, 1, time.Millisecond)
	if err != nil { // some systems let both have it
		assert.ErrorIs(t, err, bacnet.ErrPort)
	}
}

func TestNotation(t *testing.T) {
	for in, want := range map[string]string{"AI 3": "analog-input,3", "ai3": "analog-input,3", "analog-value 12": "analog-value,12", "Analog Input, 0": "analog-input,0", "analog-output,7": "analog-output,7", "0:3": "analog-input,3", "130,5": "130,5", "MSV1": "multi-state-value,1"} {
		o, err := bacnet.ParseObject(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, bacnet.ObjectText(o), in)
	}
	for _, in := range []string{"", "3", "AI", "AI -", "XY 3", "AI 4194304", "1024:1", "AI 3 x"} {
		_, err := bacnet.ParseObject(in)
		assert.Error(t, err, in)
	}
	for _, in := range []string{"", "x", "present-value[", "present-value[x]", "present-value[1", "-1"} {
		_, err := bacnet.ParseProperty(in)
		assert.Error(t, err, in)
	}
	p, err := bacnet.ParseProperty("85")
	require.NoError(t, err)
	assert.EqualValues(t, 85, p.Identifier)
	for _, bad := range []bacnet.Place{{ByID: true, ID: 4194303}, {Network: 65535, MAC: "1"}, {Network: 5}, {Network: 5, MAC: "zz"}} {
		assert.Error(t, bad.Check())
	}
	for _, mac := range []string{"5", "0a:1b:2c", "10.0.0.5:47808"} {
		assert.NoError(t, bacnet.Place{Network: 5, MAC: mac}.Check(), mac)
	}
}
