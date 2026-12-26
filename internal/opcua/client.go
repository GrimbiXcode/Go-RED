package opcua

import (
	"cmp"
	"context"
	"crypto/rsa"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"time"

	gopcua "github.com/gopcua/opcua"
	"github.com/gopcua/opcua/ua"
	"github.com/gopcua/opcua/uacp"
)

const (
	// probeEvery is how often an idle connection is tried, which also keeps
	// the session from ending.
	probeEvery     = 10 * time.Second
	sessionTimeout = 2 * time.Minute
	// repairTime is how long the library may try to continue a session with
	// its subscriptions, which loses nothing. After that everything begins
	// anew, in case the server has another certificate or other settings.
	repairTime   = 30 * time.Second
	repairPause  = 2 * time.Second
	firstPause   = time.Second
	longestPause = 30 * time.Second
	closeTime    = 2 * time.Second
	// itemsPerRequest bounds a request to a server that names no limit.
	itemsPerRequest = 500
)

// Nodes that every server has.
var (
	nodeCurrentTime = ua.NewNumericNodeID(0, 2258)
	nodeState       = ua.NewNumericNodeID(0, 2259)
	nodeLimits      = []uint32{11705, 11707, 11710, 11714} // as in limits
)

// Settings say how to connect.
type Settings struct {
	URL          string
	Mode, Policy string
	Login        string
	User         string
	Password     string
	Trust        Trust
	// Own is the certificate of this client, for connections with security.
	Own func() (*tls.Certificate, error)
	// UserCertificate logs in with LoginCertificate.
	UserCertificate func() (*tls.Certificate, error)
	// Dialer makes the network connection.
	Dialer func() (*net.Dialer, error)
	Name   string // of this client, as the server shows it
	// Timeout is how long to wait for an answer.
	Timeout time.Duration
}

// Client is a connection to a server that is made for the first request and
// again whenever it is lost. It is safe for concurrent use.
type Client struct {
	settings Settings
	start    sync.Once
	stop     context.CancelFunc
	ctx      context.Context
	done     chan struct{}

	mu      sync.Mutex
	session *session
	err     error         // why there is no usable session; nil: not tried yet
	changed chan struct{} // closed when session or err change
}

// New returns a client that has not connected yet. Close ends it.
func New(s Settings) *Client {
	ctx, stop := context.WithCancel(context.Background())
	return &Client{settings: s, ctx: ctx, stop: stop, done: make(chan struct{}), changed: make(chan struct{})}
}

// Close ends the connection.
func (c *Client) Close() {
	c.stop()
	c.start.Do(func() { close(c.done) }) // it never ran
	<-c.done
}

// session is one connection with a session of the server.
type session struct {
	*gopcua.Client
	timeout time.Duration
	gone    chan struct{} // closed once it is given up
	state   chan struct{} // told that the state of the connection changed
	limits  limits

	mu      sync.Mutex
	kinds   map[string]kind
	methods map[string]*method
}

// limits are how many nodes one request may name.
type limits struct{ read, write, browse, monitor int }

// set publishes what the state of the connection is.
func (c *Client) set(s *session, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.session, c.err = s, err
	close(c.changed)
	c.changed = make(chan struct{})
}

// current returns the session if it is usable now, or why it is not, which is
// nil as long as the first attempt goes on.
func (c *Client) current() (*session, error, <-chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return nil, c.err, c.changed
	}
	return c.session, nil, c.changed
}

// connected returns the session. It waits for the first attempt to connect,
// but not for a server that is known to be away.
func (c *Client) connected(ctx context.Context) (*session, error) {
	c.start.Do(func() { go c.run() })
	for {
		s, err, changed := c.current()
		if s != nil || err != nil {
			return s, err
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.ctx.Done():
			return nil, ErrNotConnected
		}
	}
}

// run keeps the connection until Close.
func (c *Client) run() {
	defer close(c.done)
	pause := firstPause
	for c.ctx.Err() == nil {
		s, err := c.open(c.ctx)
		if err != nil {
			c.set(nil, err)
			select {
			case <-time.After(pause):
			case <-c.ctx.Done():
			}
			pause = min(2*pause, longestPause)
			continue
		}
		pause = firstPause
		c.set(s, nil)
		c.watch(s)
		c.set(nil, ErrNotConnected)
		s.end()
	}
}

func (s *session) end() {
	close(s.gone)
	ctx, cancel := context.WithTimeout(context.Background(), closeTime)
	defer cancel()
	_ = s.Close(ctx)
}

// watch returns when the session is of no use any more.
func (c *Client) watch(s *session) {
	probe := time.NewTicker(probeEvery)
	defer probe.Stop()
	namespaces := s.Namespaces()
	var givenUp <-chan time.Time // set while the library repairs it
	failures := 0
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-givenUp:
			return
		case <-s.state:
			switch s.State() {
			case gopcua.Closed:
				return
			case gopcua.Connected:
				if givenUp == nil {
					continue
				}
				if !slices.Equal(namespaces, s.Namespaces()) {
					return // the IDs that subscriptions use mean something else
				}
				s.forget()
				givenUp, failures = nil, 0
				c.set(s, nil)
			default:
				if givenUp == nil {
					givenUp = time.After(repairTime)
					c.set(s, ErrNotConnected)
				}
			}
		case <-probe.C:
			if givenUp != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(c.ctx, max(s.timeout, probeEvery))
			_, err := s.read(ctx, []*ua.NodeID{nodeState}, ua.AttributeIDValue)
			cancel()
			if err == nil {
				failures = 0
			} else if failures++; failures >= 2 {
				return // connected, but nobody answers
			}
		}
	}
}

// forget drops what a restarted server may answer in another way.
func (s *session) forget() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kinds, s.methods = map[string]kind{}, map[string]*method{}
}

func (c *Client) dialer() (*uacp.Dialer, error) {
	d := gopcua.DefaultDialer()
	dialer, err := c.settings.Dialer()
	if err != nil {
		return nil, err
	}
	dialer.Timeout = c.settings.Timeout
	d.Dialer = dialer
	return d, nil
}

// endpoints asks the server how it lets clients connect. Nothing protects the
// answer; the certificate in it is checked before it is used.
func (c *Client) endpoints(ctx context.Context) ([]*ua.EndpointDescription, error) {
	dialer, err := c.dialer()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*c.settings.Timeout)
	defer cancel()
	endpoints, err := gopcua.GetEndpoints(ctx, c.settings.URL, gopcua.Dialer(dialer), gopcua.RequestTimeout(c.settings.Timeout), gopcua.AutoReconnect(false))
	if err != nil {
		return nil, connecting(err)
	}
	return endpoints, nil
}

// connecting is the error of an attempt to connect.
func connecting(err error) error {
	var code ua.StatusCode
	if errors.As(err, &code) && refused[code] {
		return setupError{Status(code)}
	}
	if err = tidy(err); errors.Is(err, ErrNotConnected) {
		return errors.New("the server closed the connection") // it is what comes instead of a reason
	}
	return err
}

func (c *Client) open(ctx context.Context) (*session, error) {
	set := c.settings
	endpoints, err := c.endpoints(ctx)
	if err != nil {
		return nil, err
	}
	endpoint, err := choose(endpoints, set.Mode, set.Policy, set.Login)
	if err != nil {
		return nil, err
	}
	if set.Mode != ModeNone {
		if err := set.Trust.check(endpoint.ServerCertificate, hostOf(set.URL)); err != nil {
			return nil, err
		}
	}
	options, err := c.options(endpoint)
	if err != nil {
		return nil, err
	}
	s := &session{timeout: set.Timeout, gone: make(chan struct{}), state: make(chan struct{}, 1)}
	s.forget()
	options = append(options, gopcua.StateChangedFunc(func(gopcua.ConnState) {
		select {
		case s.state <- struct{}{}:
		default: // told already; it asks for the state itself
		}
	}))
	if s.Client, err = gopcua.NewClient(set.URL, options...); err != nil {
		return nil, setupError{err}
	}
	// Several requests in a row, and RSA is slow on a small PLC.
	ctx, cancel := context.WithTimeout(ctx, 4*set.Timeout)
	defer cancel()
	if err := s.Connect(ctx); err != nil {
		s.discard()
		return nil, connecting(err)
	}
	if err := s.readLimits(ctx); err != nil {
		s.discard()
		return nil, connecting(err)
	}
	return s, nil
}

// discard closes what a failed attempt left open.
func (s *session) discard() {
	ctx, cancel := context.WithTimeout(context.Background(), closeTime)
	defer cancel()
	_ = s.Close(ctx)
}

func (c *Client) options(endpoint *ua.EndpointDescription) ([]gopcua.Option, error) {
	set := c.settings
	dialer, err := c.dialer()
	if err != nil {
		return nil, err
	}
	options := []gopcua.Option{
		gopcua.Dialer(dialer), gopcua.RequestTimeout(set.Timeout), gopcua.SessionTimeout(sessionTimeout),
		gopcua.AutoReconnect(true), gopcua.ReconnectInterval(repairPause),
		gopcua.ApplicationName(set.Name), gopcua.ProductURI("urn:go-red"), gopcua.SessionName(set.Name),
	}
	if set.Mode != ModeNone {
		cert, key, err := rsaPair(set.Own)
		if err != nil {
			return nil, setupError{fmt.Errorf("the certificate of Go-RED: %w", err)}
		}
		options = append(options, gopcua.Certificate(cert), gopcua.PrivateKey(key))
	}
	switch set.Login {
	case LoginUser:
		options = append(options, gopcua.AuthUsername(set.User, set.Password))
	case LoginCertificate:
		cert, key, err := rsaPair(set.UserCertificate)
		if err != nil {
			return nil, setupError{fmt.Errorf("the certificate to log in with: %w", err)}
		}
		options = append(options, gopcua.AuthCertificate(cert), gopcua.AuthPrivateKey(key))
	default:
		options = append(options, gopcua.AuthAnonymous())
	}
	return append(options, gopcua.SecurityFromEndpoint(endpoint, logins[set.Login])), nil
}

// Own is the certificate that the server has to accept.
func (c *Client) Own() (*tls.Certificate, error) { return c.settings.Own() }

func rsaPair(load func() (*tls.Certificate, error)) ([]byte, *rsa.PrivateKey, error) {
	if load == nil {
		return nil, nil, errors.New("there is none")
	}
	cert, err := load()
	if err != nil {
		return nil, nil, err
	}
	key, ok := cert.PrivateKey.(*rsa.PrivateKey)
	if !ok || len(cert.Certificate) == 0 {
		return nil, nil, errors.New("OPC UA needs one with an RSA key")
	}
	return cert.Certificate[0], key, nil
}

func (s *session) readLimits(ctx context.Context) error {
	ids := make([]*ua.NodeID, len(nodeLimits))
	for i, id := range nodeLimits {
		ids[i] = ua.NewNumericNodeID(0, id)
	}
	s.limits = limits{1, 1, 1, 1} // until they are known
	values, err := s.read(ctx, ids, ua.AttributeIDValue)
	if err != nil {
		return err
	}
	for i, limit := range []*int{&s.limits.read, &s.limits.write, &s.limits.browse, &s.limits.monitor} {
		*limit = itemsPerRequest
		// 0 means that there is none; many servers do not have the node.
		if n, ok := toInteger(fromVariant(values[i].Value, nil)); ok && n.IsInt64() && n.Int64() > 0 {
			*limit = int(min(n.Int64(), itemsPerRequest))
		}
	}
	return nil
}

// each calls do with parts of n items that one request may have.
func each(n, limit int, do func(from, to int) error) error {
	for from := 0; from < n; from += limit {
		if err := do(from, min(from+limit, n)); err != nil {
			return err
		}
	}
	return nil
}

// read returns one attribute of every node.
func (s *session) read(ctx context.Context, ids []*ua.NodeID, attribute ua.AttributeID) ([]*ua.DataValue, error) {
	var out []*ua.DataValue
	err := each(len(ids), s.limits.read, func(from, to int) error {
		req := &ua.ReadRequest{TimestampsToReturn: ua.TimestampsToReturnBoth}
		for _, id := range ids[from:to] {
			req.NodesToRead = append(req.NodesToRead, &ua.ReadValueID{NodeID: id, AttributeID: attribute, DataEncoding: &ua.QualifiedName{}})
		}
		res, err := s.Client.Read(ctx, req)
		if err != nil {
			return err
		}
		if len(res.Results) != to-from {
			return errors.New("the server answered with another number of values")
		}
		out = append(out, res.Results...)
		return nil
	})
	return out, err
}

func (s *session) resolve(addresses []Address) ([]*ua.NodeID, []error) {
	ids, errs := make([]*ua.NodeID, len(addresses)), make([]error, len(addresses))
	for i, a := range addresses {
		ids[i], errs[i] = a.resolve(s.Namespaces())
	}
	return ids, errs
}

// Read returns the values of the nodes, in their order. A node without a
// value has its reason in Status; the error is about all of them.
func (c *Client) Read(ctx context.Context, addresses []Address) ([]Value, error) {
	s, err := c.connected(ctx)
	if err != nil {
		return nil, err
	}
	all, errs := s.resolve(addresses)
	out := make([]Value, len(addresses))
	var ids []*ua.NodeID
	var at []int
	for i, id := range all {
		if errs[i] != nil {
			out[i].Status = Status(ua.StatusBadNodeIDUnknown)
			continue
		}
		ids, at = append(ids, id), append(at, i)
	}
	values, err := s.read(ctx, ids, ua.AttributeIDValue)
	if err != nil {
		return nil, tidy(err)
	}
	for i, v := range values {
		out[at[i]] = valueOf(v, s.Namespaces())
	}
	return out, nil
}

// Write is a value for a node. Name is what errors call it.
type Write struct {
	Name    string
	Address Address
	Value   any
}

// Write writes the values with as few requests as possible. Nothing is
// written if one of them does not fit its node.
func (c *Client) Write(ctx context.Context, writes []Write) error {
	s, err := c.connected(ctx)
	if err != nil {
		return err
	}
	ids := make([]*ua.NodeID, len(writes))
	for i, w := range writes {
		if ids[i], err = w.Address.resolve(s.Namespaces()); err != nil {
			return fmt.Errorf("%s: %w", w.Name, err)
		}
	}
	kinds, err := s.kindsOf(ctx, ids)
	if err != nil {
		return tidy(err)
	}
	values := make([]*ua.WriteValue, len(writes))
	for i, w := range writes {
		if kinds[i].err != nil {
			return fmt.Errorf("%s: %w", w.Name, kinds[i].err)
		}
		v, err := toVariant(kinds[i].kind, w.Value, s.Namespaces())
		if err != nil {
			return fmt.Errorf("%s: %w", w.Name, err)
		}
		// Only the value: many servers refuse to be told its time or status.
		values[i] = &ua.WriteValue{NodeID: ids[i], AttributeID: ua.AttributeIDValue, Value: &ua.DataValue{EncodingMask: ua.DataValueValue, Value: v}}
	}
	var failed []error
	err = each(len(values), s.limits.write, func(from, to int) error {
		res, err := s.Client.Write(ctx, &ua.WriteRequest{NodesToWrite: values[from:to]})
		if err != nil {
			return err
		}
		for i, code := range res.Results {
			if !Status(code).Good() && from+i < to {
				failed = append(failed, fmt.Errorf("%s: %w", writes[from+i].Name, Status(code)))
			}
		}
		return nil
	})
	if err != nil {
		if unanswered(err) {
			return ErrUncertain
		}
		return tidy(err)
	}
	return errors.Join(failed...)
}

// typed is what a node takes, or why nobody knows.
type typed struct {
	kind
	err error
}

// kindsOf finds out what the nodes take. The answers are kept.
func (s *session) kindsOf(ctx context.Context, ids []*ua.NodeID) ([]typed, error) {
	out := make([]typed, len(ids))
	var ask []*ua.NodeID
	var at []int
	s.mu.Lock()
	for i, id := range ids {
		if k, ok := s.kinds[id.String()]; ok {
			out[i].kind = k
			continue
		}
		ask, at = append(ask, id), append(at, i)
	}
	s.mu.Unlock()
	if len(ask) == 0 {
		return out, nil
	}
	types, err := s.read(ctx, ask, ua.AttributeIDDataType)
	if err != nil {
		return nil, err
	}
	ranks, err := s.read(ctx, ask, ua.AttributeIDValueRank)
	if err != nil {
		return nil, err
	}
	for j, i := range at {
		if code := Status(types[j].Status); !code.Good() {
			out[i].err = code
			continue
		}
		k := kind{rank: -2}
		if types[j].Value != nil {
			dataType, _ := types[j].Value.Value().(*ua.NodeID)
			if k.id, err = s.builtin(ctx, dataType); err != nil {
				return nil, err
			}
		}
		if ranks[j].Value != nil && Status(ranks[j].Status).Good() {
			if rank, ok := ranks[j].Value.Value().(int32); ok {
				k.rank = rank
			}
		}
		if k.id == ua.TypeIDVariant { // any type: what it has now
			now, err := s.read(ctx, ids[i:i+1], ua.AttributeIDValue)
			if err != nil {
				return nil, err
			}
			if now[0].Value == nil || now[0].Value.Type() == ua.TypeIDNull {
				out[i].err = errors.New("the server does not say which type the value has")
				continue
			}
			k.id = now[0].Value.Type()
			out[i].kind = k
			continue // another one may be written next
		}
		out[i].kind = k
		s.mu.Lock()
		s.kinds[ids[i].String()] = k
		s.mu.Unlock()
	}
	return out, nil
}

const (
	refHierarchical = 33
	refSubtype      = 45
	refProperty     = 46
	refComponent    = 47
)

// builtin returns the type that values of a data type are sent as:
// TypeIDVariant if it is open.
func (s *session) builtin(ctx context.Context, dataType *ua.NodeID) (ua.TypeID, error) {
	for range 20 {
		if dataType == nil {
			break
		}
		if dataType.Namespace() == 0 {
			switch id := dataType.IntID(); {
			case id >= 1 && id <= 23:
				return ua.TypeID(id), nil
			case id == 29: // an enumeration
				return ua.TypeIDInt32, nil
			case id == 24 || id == 26 || id == 27 || id == 28:
				return ua.TypeIDVariant, nil
			}
		}
		refs, err := s.references(ctx, dataType, ua.BrowseDirectionInverse, refSubtype, 0)
		if err != nil {
			return 0, err
		}
		if len(refs) == 0 {
			break
		}
		dataType = local(refs[0].NodeID, s.Namespaces())
	}
	return ua.TypeIDVariant, nil
}

// references follows the references of a node of one type and its subtypes.
func (s *session) references(ctx context.Context, id *ua.NodeID, direction ua.BrowseDirection, reference uint32, classes ua.NodeClass) ([]*ua.ReferenceDescription, error) {
	res, err := s.Client.Browse(ctx, &ua.BrowseRequest{NodesToBrowse: []*ua.BrowseDescription{{
		NodeID: id, BrowseDirection: direction, ReferenceTypeID: ua.NewNumericNodeID(0, reference), IncludeSubtypes: true,
		NodeClassMask: uint32(classes), ResultMask: uint32(ua.BrowseResultMaskAll),
	}}})
	if err != nil {
		return nil, err
	}
	var out []*ua.ReferenceDescription
	results := res.Results
	for {
		if len(results) != 1 {
			return nil, errors.New("the server answered with another number of nodes")
		}
		if code := Status(results[0].StatusCode); !code.Good() {
			return nil, code
		}
		out = append(out, results[0].References...)
		next := results[0].ContinuationPoint
		if len(next) == 0 {
			return out, nil
		}
		// Asked with ReleaseContinuationPoints, it only frees the memory that
		// the server keeps for the rest.
		enough := len(out) >= maxReferences
		more, err := s.BrowseNext(ctx, &ua.BrowseNextRequest{ContinuationPoints: [][]byte{next}, ReleaseContinuationPoints: enough})
		if enough {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		results = more.Results
	}
}

// sortedOffers describes how a server lets clients connect, the best first.
func sortedOffers(endpoints []*ua.EndpointDescription) []Offer {
	var out []Offer
	for _, e := range usable(endpoints) {
		o := offerOf(e)
		if !slices.ContainsFunc(out, func(other Offer) bool { return other.Mode == o.Mode && other.Policy == o.Policy }) {
			out = append(out, o)
		}
	}
	order := []string{ModeEncrypt, ModeSign, ModeNone}
	all := slices.Concat(Policies, OldPolicies)
	slices.SortStableFunc(out, func(a, b Offer) int {
		return cmp.Or(cmp.Compare(slices.Index(order, a.Mode), slices.Index(order, b.Mode)), cmp.Compare(slices.Index(all, a.Policy), slices.Index(all, b.Policy)))
	})
	return out
}

// Discover asks a server how it lets clients connect and for its certificate,
// which is nil if it has none. It logs in nowhere.
func (c *Client) Discover(ctx context.Context) ([]Offer, *Certificate, error) {
	endpoints, err := c.endpoints(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range usable(endpoints) {
		if len(e.ServerCertificate) == 0 {
			continue
		}
		cert, err := Describe(e.ServerCertificate)
		if err != nil {
			return nil, nil, err
		}
		return sortedOffers(endpoints), &cert, nil
	}
	return sortedOffers(endpoints), nil, nil
}
