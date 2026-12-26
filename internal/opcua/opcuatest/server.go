// Package opcuatest provides a small OPC UA server for tests.
package opcuatest

import (
	"context"
	"crypto/rsa"
	"crypto/tls"
	"io"
	"log"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gopcua/opcua/id"
	"github.com/gopcua/opcua/server"
	"github.com/gopcua/opcua/ua"
	"github.com/gopcua/opcua/uasc"
	"github.com/stretchr/testify/require"
)

// Namespace is the URI of the values.
const Namespace = "urn:gored:test"

// Server has an object "Line" with the variables Speed (Float, 1.5), Count
// (Int32, 7), Big (Int64), On, Text, Raw, List (Double[]), Fixed (UInt16, not
// writable) and Fault (a bad value), and the method Add. The ID of each is
// its name.
type Server struct {
	// conns go through gate to the server of the library, which is slow to
	// end them by itself.
	gate  net.Listener
	conns []net.Conn

	t      testing.TB
	port   int
	secure *tls.Certificate
	calls  Calls

	mu     sync.Mutex
	server *server.Server
	stop   context.CancelFunc
	nodes  map[string]*server.Node
	values map[string]*ua.DataValue // the library would not lock them
	moved  bool                     // another namespace comes first
}

// Calls answers a call of the method Add.
type Calls func(a, b float64) (float64, ua.StatusCode)

// New starts a server until the test ends. With a certificate it only takes
// encrypted connections.
func New(t testing.TB, certificate *tls.Certificate) *Server {
	t.Helper()
	log.SetOutput(io.Discard) // the library reports every start
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	s := &Server{t: t, port: l.Addr().(*net.TCPAddr).Port, secure: certificate}
	require.NoError(t, l.Close())
	s.calls = func(a, b float64) (float64, ua.StatusCode) { return a + b, ua.StatusOK }
	s.Start()
	t.Cleanup(s.Stop)
	return s
}

// OnCall sets what the method Add does.
func (s *Server) OnCall(calls Calls) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = calls
}

// URL is the address of the server.
func (s *Server) URL() string { return "opc.tcp://127.0.0.1:" + strconv.Itoa(s.port) }

// Stop ends the server and its connections.
func (s *Server) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server != nil {
		_ = s.gate.Close()
		for _, c := range s.conns {
			_ = c.Close()
		}
		s.stop()
		go s.server.Close()
		s.server, s.conns = nil, nil
	}
}

// Move gives the namespace another number from the next Start on.
func (s *Server) Move() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.moved = true
}

// Start starts the server again after Stop, with the values as at first.
func (s *Server) Start() {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(s.t, err)
	inner := free.Addr().(*net.TCPAddr).Port
	require.NoError(s.t, free.Close())
	options := []server.Option{server.EndPoint("127.0.0.1", inner), server.EndPoint("127.0.0.1", s.port), server.EnableAuthMode(ua.UserTokenTypeAnonymous)}
	if s.secure == nil {
		options = append(options, server.EnableSecurity("None", ua.MessageSecurityModeNone))
	} else {
		options = append(options, server.EnableSecurity("Basic256Sha256", ua.MessageSecurityModeSignAndEncrypt),
			server.Certificate(s.secure.Certificate[0]), server.PrivateKey(s.secure.PrivateKey.(*rsa.PrivateKey)))
	}
	srv := server.New(options...)
	if s.moved {
		server.NewNodeNameSpace(srv, "urn:other")
	}
	s.fill(srv)
	// The first one that is registered counts, and Start registers the rest.
	srv.RegisterHandler(id.CallRequest_Encoding_DefaultBinary, s.call)
	srv.RegisterHandler(id.WriteRequest_Encoding_DefaultBinary, s.write)
	ctx, stop := context.WithCancel(context.Background())
	require.NoError(s.t, srv.Start(ctx))
	s.gate, err = net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(s.port))
	require.NoError(s.t, err)
	go s.forward(s.gate, "127.0.0.1:"+strconv.Itoa(inner))
	s.server, s.stop = srv, stop
}

// forward connects clients with the server until Stop cuts them off.
func (s *Server) forward(gate net.Listener, inner string) {
	for {
		client, err := gate.Accept()
		if err != nil {
			return
		}
		target, err := net.Dial("tcp", inner)
		if err != nil {
			_ = client.Close()
			continue
		}
		s.mu.Lock()
		if s.gate != gate || s.server == nil {
			_, _ = client.Close(), target.Close()
		}
		s.conns = append(s.conns, client, target)
		s.mu.Unlock()
		copyTo := func(to, from net.Conn) {
			_, _ = io.Copy(to, from)
			_, _ = to.Close(), from.Close()
		}
		go copyTo(client, target)
		go copyTo(target, client)
	}
}

func (s *Server) fill(srv *server.Server) {
	space := server.NewNodeNameSpace(srv, Namespace)
	ns := space.ID()
	line := server.NewNode(ua.NewStringNodeID(ns, "Line"), attributes(ua.NodeClassObject, "Line"), nil, nil)
	space.AddNode(line)
	root, err := srv.Namespace(0)
	require.NoError(s.t, err)
	root.Objects().AddRef(line, id.Organizes, true)
	s.nodes, s.values = map[string]*server.Node{}, map[string]*ua.DataValue{}
	for _, v := range []struct {
		name  string
		value any
		kind  uint32
		rank  int32
		level ua.AccessLevelType
	}{
		{"Speed", float32(1.5), id.Float, -1, 3}, {"Count", int32(7), id.Int32, -1, 3}, {"Big", int64(1 << 60), id.Int64, -1, 3},
		{"On", true, id.Boolean, -1, 3}, {"Text", "hello", id.String, -1, 3}, {"Raw", []byte{1, 2}, id.ByteString, -1, 3},
		{"List", []float64{1, 2.5}, id.Double, 1, 3}, {"Fixed", uint16(3), id.UInt16, -1, 1}, {"Fault", nil, id.Double, -1, 3},
	} {
		s.values[v.name] = &ua.DataValue{EncodingMask: ua.DataValueStatusCode, Status: ua.StatusBadSensorFailure}
		if v.value != nil {
			s.values[v.name] = valueNow(v.value)
		}
		n := server.NewVariableNode(ua.NewStringNodeID(ns, v.name), v.name, func() *ua.DataValue {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.values[v.name]
		})
		for attribute, value := range map[ua.AttributeID]any{ua.AttributeIDDataType: ua.NewNumericNodeID(0, v.kind), ua.AttributeIDValueRank: v.rank,
			ua.AttributeIDAccessLevel: byte(v.level), ua.AttributeIDUserAccessLevel: byte(v.level)} {
			require.NoError(s.t, n.SetAttribute(attribute, server.DataValueFromValue(value)))
		}
		space.AddNode(n)
		line.AddRef(n, id.HasComponent, true)
		s.nodes[v.name] = n
	}
	add := server.NewNode(ua.NewStringNodeID(ns, "Add"), attributes(ua.NodeClassMethod, "Add"), nil, nil)
	double := ua.NewNumericNodeID(0, id.Double)
	inputs := []*ua.ExtensionObject{}
	for _, name := range []string{"a", "b"} {
		inputs = append(inputs, ua.NewExtensionObject(&ua.Argument{Name: name, DataType: double, ValueRank: -1, ArrayDimensions: []uint32{}, Description: ua.NewLocalizedText(name)}))
	}
	arguments := server.NewVariableNode(ua.NewStringNodeID(ns, "Add.InputArguments"), "InputArguments", inputs)
	space.AddNode(add)
	space.AddNode(arguments)
	line.AddRef(add, id.HasComponent, true)
	add.AddRef(line, id.HasComponent, false)
	add.AddRef(arguments, id.HasProperty, true)
}

func attributes(class ua.NodeClass, name string) server.Attributes {
	return server.Attributes{
		ua.AttributeIDNodeClass:   server.DataValueFromValue(uint32(class)),
		ua.AttributeIDBrowseName:  server.DataValueFromValue(&ua.QualifiedName{Name: name}),
		ua.AttributeIDDisplayName: server.DataValueFromValue(ua.NewLocalizedText(name)),
		ua.AttributeIDDataType:    server.DataValueFromValue(ua.NewNumericExpandedNodeID(0, 0)),
	}
}

func valueNow(value any) *ua.DataValue {
	v := server.DataValueFromValue(value)
	v.EncodingMask |= ua.DataValueSourceTimestamp
	return v
}

// Set changes a value as the machine would; nil makes it a bad one.
func (s *Server) Set(name string, value any) {
	v := &ua.DataValue{EncodingMask: ua.DataValueStatusCode, Status: ua.StatusBadSensorFailure}
	if value != nil {
		v = valueNow(value)
	}
	s.mu.Lock()
	s.values[name] = v
	srv, n := s.server, s.nodes[name]
	s.mu.Unlock()
	srv.ChangeNotification(n.ID())
}

// Get is the value the server has.
func (s *Server) Get(name string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.values[name].Value.Value()
}

// write refuses values of another type, which the library does not.
func (s *Server) write(_ *uasc.SecureChannel, r ua.Request, _ uint32) (ua.Response, error) {
	req := r.(*ua.WriteRequest)
	res := &ua.WriteResponse{ResponseHeader: header(req.RequestHeader)}
	for _, w := range req.NodesToWrite {
		name := w.NodeID.StringID()
		s.mu.Lock()
		srv, now := s.server, s.values[name]
		code := ua.StatusOK
		switch {
		case now == nil:
			code = ua.StatusBadNodeIDUnknown
		case name == "Fixed":
			code = ua.StatusBadNotWritable
		case now.Value != nil && now.Value.Type() != w.Value.Value.Type():
			code = ua.StatusBadTypeMismatch
		default:
			s.values[name] = valueNow(w.Value.Value)
		}
		s.mu.Unlock()
		res.Results = append(res.Results, code)
		if code == ua.StatusOK && srv != nil {
			srv.ChangeNotification(w.NodeID)
		}
	}
	return res, nil
}

func header(h *ua.RequestHeader) *ua.ResponseHeader {
	return &ua.ResponseHeader{Timestamp: time.Now(), RequestHandle: h.RequestHandle, ServiceDiagnostics: &ua.DiagnosticInfo{}, StringTable: []string{}, AdditionalHeader: ua.NewExtensionObject(nil)}
}

func (s *Server) call(_ *uasc.SecureChannel, r ua.Request, _ uint32) (ua.Response, error) {
	s.mu.Lock()
	calls := s.calls
	s.mu.Unlock()
	req := r.(*ua.CallRequest)
	res := &ua.CallResponse{ResponseHeader: header(req.RequestHeader)}
	for _, m := range req.MethodsToCall {
		sum, code := calls(m.InputArguments[0].Float(), m.InputArguments[1].Float())
		res.Results = append(res.Results, &ua.CallMethodResult{StatusCode: code, OutputArguments: []*ua.Variant{ua.MustVariant(sum)}})
	}
	return res, nil
}
